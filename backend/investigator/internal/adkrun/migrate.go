package adkrun

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/vectorstore"
)

var (
	ErrStageIncomplete = errors.New("尚未完成全部记忆的新模型编码，请继续 /stage")
	ErrInactiveSpace   = errors.New("当前模型与已启用的向量空间不符，请切换模型")
)

const migrationSchema = `
CREATE TABLE IF NOT EXISTS af_embedding_stage(
    id TEXT NOT NULL, version INTEGER NOT NULL, space TEXT NOT NULL, vector TEXT NOT NULL,
    PRIMARY KEY(id,space)
);
CREATE TRIGGER IF NOT EXISTS af_drop_stage AFTER UPDATE OF version ON af_vector_state
WHEN OLD.version<>NEW.version
BEGIN DELETE FROM af_embedding_stage WHERE id=NEW.id; END;
-- 最后一条分享被撤回或过期后，不再约束下一次新分享。
CREATE TRIGGER IF NOT EXISTS af_unpin_after_forget AFTER DELETE ON af_memories
BEGIN
    DELETE FROM af_active_space WHERE user_id=(SELECT user_id FROM af_tasks WHERE id=OLD.session_id)
    AND NOT EXISTS (SELECT 1 FROM af_memories m JOIN af_tasks a ON m.session_id=a.id
        WHERE a.user_id=af_active_space.user_id);
END;
CREATE TRIGGER IF NOT EXISTS af_unpin_after_expiry AFTER DELETE ON af_tasks
BEGIN
    DELETE FROM af_active_space WHERE user_id=OLD.user_id
    AND NOT EXISTS (SELECT 1 FROM af_memories m JOIN af_tasks a ON m.session_id=a.id
        WHERE a.user_id=OLD.user_id);
END;
-- 约束尚未升级的旧客户端。切换事务先写入新空间，再更新记忆。
CREATE TRIGGER IF NOT EXISTS af_guard_insert BEFORE INSERT ON af_memories
WHEN EXISTS (SELECT 1 FROM af_tasks a JOIN af_active_space h USING(user_id)
    WHERE a.id=NEW.session_id AND h.space<>NEW.space)
BEGIN SELECT RAISE(ABORT,'inactive embedding space'); END;
CREATE TRIGGER IF NOT EXISTS af_guard_space BEFORE UPDATE OF space ON af_memories
WHEN EXISTS (SELECT 1 FROM af_tasks a JOIN af_active_space h USING(user_id)
    WHERE a.id=NEW.session_id AND h.space<>NEW.space)
BEGIN SELECT RAISE(ABORT,'inactive embedding space'); END;`

func (s *SQLiteTasks) checkSpace(ctx context.Context, user string, writing bool) error {
	var active string
	err := s.db.QueryRowContext(ctx, "SELECT space FROM af_active_space WHERE user_id=?", user).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	// 老库可能同时存有多个空间。迁移期间保持各自的只读视图，禁止普通写入。
	if active == "" && !writing {
		return nil
	}
	if active != s.embedder.Space() {
		return ErrInactiveSpace
	}
	return nil
}

type sourceFact struct {
	id, task, tool, evidence, binding, events string
	version                                   int64
	turn                                      int
}

// 只取尚未准备好的来源。重启后继续，无需另外维护页码。
func (s *SQLiteTasks) unprepared(ctx context.Context, user string, limit int) ([]sourceFact, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT v.id,v.version,a.task_id,m.turn,m.tool,m.evidence_id,a.binding,r.events
        FROM af_memories m JOIN af_tasks a ON m.session_id=a.id
        JOIN af_vector_state v USING(session_id,turn,tool)
        JOIN af_turns r USING(session_id,turn)
        LEFT JOIN af_embedding_stage z ON z.id=v.id AND z.version=v.version AND z.space=?
        WHERE a.user_id=? AND m.space<>? AND z.id IS NULL
        AND r.created_at>unixepoch()-? AND a.updated_at>unixepoch()-?
        ORDER BY v.rowid LIMIT ?`, s.embedder.Space(), user, s.embedder.Space(), retentionSeconds, retentionSeconds, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []sourceFact
	for rows.Next() {
		var f sourceFact
		if err := rows.Scan(&f.id, &f.version, &f.task, &f.turn, &f.tool, &f.evidence, &f.binding, &f.events); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *SQLiteTasks) stageOne(ctx context.Context, user string, f sourceFact) (int, error) {
	key := TaskKey{user, f.task}
	t, err := s.load(ctx, key)
	if err != nil {
		return 0, err
	}
	scope, err := s.refresh(ctx, key, t.target, t.scope)
	if err != nil {
		return 0, err
	}
	var row conversationTurn
	if json.Unmarshal([]byte(f.events), &row) != nil {
		return 0, ErrNoObservation
	}
	turn := row.summaryTurn(f.turn, scope)
	for _, fact := range turn.Facts {
		if fact.Tool != f.tool || fact.EvidenceID != f.evidence {
			continue
		}
		turn.Facts = []HistoricalObservation{fact}
		entries, err := s.index(ctx, key, turn)
		if err != nil {
			return 0, err
		}
		if !s.allow(user, t.target) {
			return 0, ErrTaskUnavailable
		}
		if !vectorstore.ValidEmbedding(entries[0].vector) {
			return 0, vectorstore.ErrInvalidVector
		}
		raw, err := json.Marshal(entries[0].vector)
		if err != nil {
			return 0, err
		}
		// Embedding 结束后重查来源版本和共享关系，撤回或更新会让本次插入影响 0 行。
		result, err := s.db.ExecContext(ctx, `INSERT INTO af_embedding_stage(id,version,space,vector)
            SELECT v.id,v.version,?,? FROM af_vector_state v JOIN af_memories m USING(session_id,turn,tool)
            JOIN af_turns r USING(session_id,turn) JOIN af_tasks a ON a.id=m.session_id
            WHERE v.id=? AND v.version=? AND a.id=? AND a.user_id=? AND a.binding=? AND r.events=?
            AND r.created_at>unixepoch()-? AND a.updated_at>unixepoch()-?
            ON CONFLICT(id,space) DO NOTHING`, s.embedder.Space(), string(raw), f.id, f.version, t.id, user,
			f.binding, f.events, retentionSeconds, retentionSeconds)
		if err != nil {
			return 0, err
		}
		n, err := result.RowsAffected()
		return int(n), err
	}
	return 0, ErrNoObservation
}

func (s *SQLiteTasks) Stage(ctx context.Context, user string, limit int) (int, error) {
	if s.projection == nil {
		return 0, errNoProjection
	}
	if limit < 1 || limit > 256 {
		return 0, errors.New("迁移批量须为 1 到 256")
	}
	// 从旧库首次发起迁移时固定原空间，避免准备中的客户端通过 /remember 提前切换单行。
	// 若历史数据本身混合多个空间，不猜测哪一个在用，阻止普通写入直到显式完成迁移。
	if _, err := s.db.ExecContext(ctx, `INSERT INTO af_active_space(user_id,space)
        SELECT a.user_id,CASE WHEN count(DISTINCT m.space)=1 THEN min(m.space) ELSE '' END
        FROM af_memories m JOIN af_tasks a ON a.id=m.session_id
        WHERE a.user_id=? GROUP BY a.user_id ON CONFLICT(user_id) DO NOTHING`, user); err != nil {
		return 0, err
	}
	batch, err := s.unprepared(ctx, user, limit)
	if err != nil {
		return 0, err
	}
	staged := 0
	for _, f := range batch {
		n, err := s.stageOne(ctx, user, f)
		if err != nil {
			return staged, err
		}
		staged += n
	}
	return staged, nil
}

// Activate 在一个短写事务内完成覆盖检查和切换。所有耗时的推理都已在 Stage 里完成。
func (s *SQLiteTasks) Activate(ctx context.Context, user string) (int, error) {
	if s.projection == nil {
		return 0, errNoProjection
	}
	if err := s.prune(ctx); err != nil {
		return 0, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	target := s.embedder.Space()
	if _, err := tx.ExecContext(ctx, `INSERT INTO af_active_space(user_id,space) VALUES(?,?)
        ON CONFLICT(user_id) DO UPDATE SET space=excluded.space`, user, target); err != nil {
		return 0, err
	}
	if err := s.checkCoverage(ctx, tx, user, target); err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `UPDATE af_memories AS m SET vector=z.vector,space=z.space
        FROM af_vector_state v JOIN af_embedding_stage z ON z.id=v.id AND z.version=v.version
        JOIN af_tasks a ON a.id=v.session_id
        WHERE a.user_id=? AND z.space=? AND m.space<>? AND m.session_id=v.session_id
          AND m.turn=v.turn AND m.tool=v.tool`, user, target, target)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return int(n), nil
}

func (s *SQLiteTasks) checkCoverage(ctx context.Context, tx *sql.Tx, user, target string) error {
	rows, err := tx.QueryContext(ctx, `SELECT DISTINCT json_extract(a.binding,'$.target'),m.space<>? AND z.id IS NULL
        FROM af_memories m JOIN af_tasks a ON m.session_id=a.id
        LEFT JOIN af_vector_state v USING(session_id,turn,tool)
        LEFT JOIN af_embedding_stage z ON z.id=v.id AND z.version=v.version AND z.space=?
        WHERE a.user_id=?`, target, target, user)
	if err != nil {
		return err
	}
	defer rows.Close()
	anyRows := false
	for rows.Next() {
		anyRows = true
		var name string
		var missing bool
		if err := rows.Scan(&name, &missing); err != nil {
			return err
		}
		resource, err := ops.ParseTarget(name)
		if err != nil || !s.allow(user, resource) {
			return ErrTaskUnavailable
		}
		if missing {
			return ErrStageIncomplete
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !anyRows {
		return ErrNoObservation
	}
	return nil
}
