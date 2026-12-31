package adkrun

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

// 每次申请占一个问次。只有完成的问次在 af_turns 里有记录。
// 自增 id 将删除后重建的同名任务与旧任务区分开，防止迟到的写入。
const schema = `
CREATE TABLE IF NOT EXISTS af_tasks (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id TEXT NOT NULL,
    task_id TEXT NOT NULL,
    binding TEXT NOT NULL,
    turns INTEGER NOT NULL DEFAULT 0,
    lease_until INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL DEFAULT (unixepoch()),
    UNIQUE(user_id, task_id)
);
CREATE TABLE IF NOT EXISTS af_turns (
    session_id INTEGER NOT NULL REFERENCES af_tasks(id) ON DELETE CASCADE,
    turn INTEGER NOT NULL,
    events TEXT NOT NULL,
    created_at INTEGER NOT NULL DEFAULT (unixepoch()),
    PRIMARY KEY(session_id, turn)
);
-- 只记录来源问次。原文由 af_turns 管理，保留期到期后引用不会读到旧内容。
CREATE TABLE IF NOT EXISTS af_context_refs (
    session_id INTEGER PRIMARY KEY REFERENCES af_tasks(id) ON DELETE CASCADE,
    goal_turn INTEGER NOT NULL,
    observation_turn INTEGER
);
-- 即使此时 0 条记忆，撤回也要阻止正在生成向量的旧请求重新分享。
CREATE TABLE IF NOT EXISTS af_share_epochs (
    session_id INTEGER PRIMARY KEY REFERENCES af_tasks(id) ON DELETE CASCADE,
    epoch INTEGER NOT NULL
);
-- 显式开始迁移时固定模型。没有启用投影的其他进程同样检查此表。
CREATE TABLE IF NOT EXISTS af_active_space (
    user_id TEXT PRIMARY KEY, space TEXT NOT NULL
);
-- 显式分享的工具观测。保留向量与来源，原记录删除时一起清理。
CREATE TABLE IF NOT EXISTS af_memories (
    session_id INTEGER NOT NULL,
    turn INTEGER NOT NULL,
    tool TEXT NOT NULL,
    evidence_id TEXT NOT NULL,
    space TEXT NOT NULL,
    vector TEXT NOT NULL,
    PRIMARY KEY(session_id,turn,tool),
    FOREIGN KEY(session_id,turn) REFERENCES af_turns(session_id,turn) ON DELETE CASCADE
);`

const (
	// 调查最多 90 秒。即使执行超时，提交仍要核对数据库时钟和问次。
	leaseSeconds     = 120
	retentionSeconds = 30 * 24 * 60 * 60
)

var ErrLeaseLost = errors.New("执行权已过期或已被接管，结果未保存")

// SQLiteTasks 仅用于同一台机器上的本地数据库。每个进程独立打开同一个文件。
type SQLiteTasks struct {
	taskHost
	db *sql.DB
}

func OpenSQLiteTasks(ctx context.Context, path string, model agent.LLMProvider, name string, reader TaskReader, allow func(string, ops.Target) bool, opts ...TaskOption) (*SQLiteTasks, error) {
	if strings.TrimSpace(path) == "" || path == ":memory:" || allow == nil || reader == nil || model == nil || strings.TrimSpace(name) == "" {
		return nil, errors.New("缺少会话数据库路径或依赖")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}
	// 把路径当作文件名，不能把其中的 ? 或 # 当作连接选项。
	u := url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(abs), "/")}
	db, err := sql.Open("sqlite", u.String()+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &SQLiteTasks{taskHost: newTaskHost(model, name, reader, allow, opts), db: db}
	if _, err = db.ExecContext(ctx, schema); err == nil {
		// 兼容 L4.2 已有的会话。只为还没有引用的任务建立索引。
		_, err = db.ExecContext(ctx, `INSERT OR IGNORE INTO af_context_refs(session_id,goal_turn,observation_turn)
			SELECT session_id,min(turn),max(CASE WHEN json_valid(events) THEN
				CASE WHEN json_array_length(events,'$.tools')>0 THEN turn END END)
			FROM af_turns WHERE session_id NOT IN (SELECT session_id FROM af_context_refs)
			GROUP BY session_id`)
	}
	if err == nil && s.projection != nil {
		err = s.installProjection(ctx)
	}
	if err == nil {
		err = s.prune(ctx)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *SQLiteTasks) Close() error { return s.db.Close() }

// 启动时清理过期内容。长时间运行的进程在读取时也执行相同的时间限制。
func (s *SQLiteTasks) prune(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM af_turns WHERE created_at<=unixepoch()-?`, retentionSeconds); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM af_tasks WHERE updated_at<=unixepoch()-? AND lease_until<=unixepoch()`, retentionSeconds)
	return err
}

func (s *SQLiteTasks) Create(ctx context.Context, key TaskKey, target ops.Target, window time.Duration) error {
	scope, err := s.bind(ctx, key, target, window)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(scope)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO af_tasks(user_id,task_id,binding) VALUES(?,?,?)
		ON CONFLICT(user_id,task_id) DO NOTHING`, key.UserID, key.TaskID, string(raw))
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return errors.New("任务名已存在，请切换任务或使用新名称")
	}
	return err
}

type savedTask struct {
	id     int64
	turns  int
	target ops.Target
	scope  ops.Scope
}

func (s *SQLiteTasks) load(ctx context.Context, key TaskKey) (savedTask, error) {
	var t savedTask
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT id,turns,binding FROM af_tasks
		WHERE user_id=? AND task_id=? AND updated_at>unixepoch()-?`, key.UserID, key.TaskID, retentionSeconds).Scan(&t.id, &t.turns, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrTaskUnavailable
	}
	if err != nil {
		return t, err
	}
	if json.Unmarshal([]byte(raw), &t.scope) != nil {
		return t, ErrTaskUnavailable
	}
	t.target, err = ops.ParseTarget(t.scope.Target)
	if err != nil || !s.allow(key.UserID, t.target) {
		return t, ErrTaskUnavailable
	}
	return t, nil
}

func (s *SQLiteTasks) State(ctx context.Context, key TaskKey) (TaskState, error) {
	t, err := s.load(ctx, key)
	if err != nil {
		return TaskState{}, err
	}
	return TaskState{Target: t.scope.Target, Service: t.scope.Service, Window: t.scope.EndUTC.Sub(t.scope.StartUTC), Turns: t.turns}, nil
}

// 取得执行权的条件和更新放在一条 SQL 里。数据库写锁只持续到语句结束。
func (s *SQLiteTasks) acquire(ctx context.Context, t savedTask) (int, error) {
	var turn int
	err := s.db.QueryRowContext(ctx, `UPDATE af_tasks
		SET turns=turns+1, lease_until=unixepoch()+?, updated_at=unixepoch()
		WHERE id=? AND turns=? AND lease_until<=unixepoch() RETURNING turns`,
		leaseSeconds, t.id, t.turns).Scan(&turn)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrTaskBusy
	}
	return turn, err
}

func (s *SQLiteTasks) release(ctx context.Context, id int64, turn int) error {
	// 原请求可能已取消。旧持有者无权清除新持有者的租约。
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, err := s.db.ExecContext(cleanup, `UPDATE af_tasks SET lease_until=0 WHERE id=? AND turns=?`, id, turn)
	return err
}

// 提交和解锁要么一起成功，要么一起回滚。模型调用在事务外进行。
func (s *SQLiteTasks) commit(ctx context.Context, id int64, turn int, events string, observed bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE af_tasks SET lease_until=0,updated_at=unixepoch()
		WHERE id=? AND turns=? AND lease_until>unixepoch()`, id, turn)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrLeaseLost
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO af_turns(session_id,turn,events) VALUES(?,?,?)`, id, turn, events); err != nil {
		return err
	}
	// 首个成功问次永远不变。没有新观测的追问保留上一次的来源。
	_, err = tx.ExecContext(ctx, `INSERT INTO af_context_refs(session_id,goal_turn,observation_turn)
		VALUES(?,?,CASE WHEN ? THEN ? END)
		ON CONFLICT(session_id) DO UPDATE SET
		observation_turn=coalesce(excluded.observation_turn,af_context_refs.observation_turn)`,
		id, turn, observed, turn)
	if err != nil {
		return err
	}
	return tx.Commit()
}
