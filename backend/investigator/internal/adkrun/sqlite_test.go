package adkrun

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

func openTasks(t *testing.T, file string, model agent.LLMProvider, reader TaskReader) *SQLiteTasks {
	t.Helper()
	s, err := OpenSQLiteTasks(t.Context(), file, model, "offline", reader, permit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestSQLiteRecover(t *testing.T) {
	file := filepath.Join(t.TempDir(), "任务 100%.sqlite")
	reader, _ := fixture(t)
	key := TaskKey{"kael", "api"}
	first := fake.New(ask(call("c1", "scrape_status")), done("商城采样"), done("其他任务"), done("其他用户"))
	s := openTasks(t, file, first, reader)
	for i, k := range []TaskKey{key, {"kael", "other"}, {"alice", "api"}} {
		target := blog
		if i == 0 {
			target = shop
		}
		if err := s.Create(t.Context(), k, target, 15*time.Minute); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Ask(t.Context(), k, "查采样"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	next := fake.New(ask(call("c1", "http_overview")), done("已核实"))
	reopened := openTasks(t, file, next, reader)
	st, err := reopened.State(t.Context(), key)
	if err != nil || st != (TaskState{"demo/shop", "api", 15 * time.Minute, 1}) || reader.reads != 1 || next.Remaining() != 2 {
		t.Fatal("恢复状态不应重跑工具和模型", st, err, reader.reads)
	}
	if err := reopened.Create(t.Context(), key, blog, 15*time.Minute); err == nil {
		t.Fatal("不能覆盖已有会话")
	}
	got, err := reopened.Ask(t.Context(), key, "现在呢？")
	if err != nil || len(got.Evidence) != 1 || got.Evidence[0].Tool != "http_overview" || reader.reads != 2 {
		t.Fatal(got, err, reader.reads)
	}
	task, history := modelInput(t, next.Requests()[0])
	if task.Goal != "查采样" || len(task.Observations) != 1 || task.Observations[0].Tool != "scrape_status" {
		t.Fatal(task)
	}
	if len(history) != 3 || history[0].Content != "查采样" || history[1].Content != "商城采样" || history[2].Content != "现在呢？" {
		t.Fatal("只应该恢复当前任务已完成的文字问答", history)
	}
	if st, err := reopened.State(t.Context(), key); err != nil || st.Turns != 2 {
		t.Fatal(st, err)
	}
}

// 两个宿主使用独立连接池和模型。模拟 A 卡住、租约超时、B 接管、A 迟到。
func TestSQLiteLeaseAndFencing(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	file := filepath.Join(t.TempDir(), "shared.sqlite")
	reader, _ := fixture(t)
	entered, resume := make(chan struct{}), make(chan struct{})
	a := openTasks(t, file, modelFunc(func(ctx context.Context, req agent.CompletionRequest) (agent.CompletionResponse, error) {
		close(entered)
		select {
		case <-resume:
			return done("旧实例迟到").Response, nil
		case <-ctx.Done():
			return agent.CompletionResponse{}, ctx.Err()
		}
	}), reader)
	m := fake.New(done("独立任务"), done("接管成功"), done("继续"))
	b := openTasks(t, file, m, reader)
	key, other := TaskKey{"kael", "api"}, TaskKey{"kael", "blog"}
	for _, k := range []TaskKey{key, other} {
		if err := a.Create(ctx, k, shop, 15*time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	finished := make(chan error, 1)
	go func() { _, err := a.Ask(ctx, key, "第一问"); finished <- err }()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := b.Ask(ctx, key, "抢写"); !errors.Is(err, ErrTaskBusy) || m.Remaining() != 3 {
		t.Fatal("同任务不能同时执行两个模型", err)
	}
	if _, err := b.Ask(ctx, other, "不同任务"); err != nil {
		t.Fatal(err)
	}
	// 直接移动数据库截止时间，无需睡两分钟。
	if _, err := b.db.ExecContext(ctx, "UPDATE af_tasks SET lease_until=unixepoch()-1 WHERE task_id='api'"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Ask(ctx, key, "接管"); err != nil {
		t.Fatal(err)
	}
	close(resume)
	select {
	case err := <-finished:
		if !errors.Is(err, ErrLeaseLost) {
			t.Fatal("旧实例不能提交结果", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := b.Ask(ctx, key, "继续"); err != nil {
		t.Fatal(err)
	}
	task, h := modelInput(t, m.Requests()[2])
	if len(h) != 3 || h[1].Content != "接管成功" || task.Goal != "接管" || task.GoalTurn != 2 {
		t.Fatal("旧结果污染新历史", h)
	}
	if st, err := a.State(ctx, key); err != nil || st.Turns != 3 {
		t.Fatal(st, err)
	}
}

func TestSQLiteAbortAndPrivacy(t *testing.T) {
	file := filepath.Join(t.TempDir(), "history.db")
	reader, _ := fixture(t)
	key := TaskKey{"kael", "api"}
	m := fake.New(ask(call("c1", "http_overview")), fake.Fail(context.Canceled),
		ask(call("c1", "scrape_status")), done("token=hidden-answer"), done("没问题"))
	s := openTasks(t, file, m, reader)
	ctx := t.Context()
	if err := s.Create(ctx, key, shop, 15*time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ask(ctx, key, "中断"); err == nil {
		t.Fatal("应中断")
	}
	if _, err := s.Ask(ctx, key, "查采样 Authorization: Bearer hidden-input"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ask(ctx, key, "继续"); err != nil {
		t.Fatal(err)
	}
	task, h := modelInput(t, m.Requests()[4])
	if len(h) != 3 || task.Goal != "" || task.GoalTurn != 2 || len(task.Observations) != 1 || task.Observations[0].Turn != 2 || strings.Contains(h[0].Content+h[1].Content, "hidden") {
		t.Fatal("恢复混入未完成或敏感消息", h)
	}
	var events string
	if err := s.db.QueryRowContext(ctx, "SELECT group_concat(events) FROM af_turns").Scan(&events); err != nil ||
		strings.Contains(events, "hidden") || strings.Contains(events, "中断") || !strings.Contains(events, "scrape_status") || !strings.Contains(events, "E001") {
		t.Fatal("敏感字段或中断的事件被写入，或缺少成功工具记录", err)
	}
}

func TestSQLiteRecheckScopeAndPermission(t *testing.T) {
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), "permissions.sqlite")
	key := TaskKey{"kael", "api"}
	base, _ := fixture(t)
	reader := &changingReader{countedReader: base}
	var denied atomic.Bool
	m := fake.New(done("首次回答"))
	s, err := OpenSQLiteTasks(ctx, file, m, "offline", reader, func(string, ops.Target) bool { return !denied.Load() })
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Create(ctx, key, shop, time.Hour); err != nil {
		t.Fatal(err)
	}
	denied.Store(true)
	if _, err := s.State(ctx, key); !errors.Is(err, ErrTaskUnavailable) {
		t.Fatal(err)
	}
	if _, err := s.Ask(ctx, key, "已撤权"); !errors.Is(err, ErrTaskUnavailable) {
		t.Fatal(err)
	}
	denied.Store(false)
	reader.revisionDelta = 1
	if _, err := s.Ask(ctx, key, "清单变更"); !errors.Is(err, ErrTaskUnavailable) {
		t.Fatal(err)
	}
	if m.Remaining() != 1 {
		t.Fatal("不应把历史发给模型")
	}
}

// 子进程领取租约后直接退出，模拟断电。父进程的数据库连接始终保持打开。
func TestSQLiteProcessExit(t *testing.T) {
	const childPath = "AGENTFORGE_TEST_CHILD_DB"
	reader, _ := fixture(t)
	key := TaskKey{"kael", "restart"}
	if path := os.Getenv(childPath); path != "" {
		m := modelFunc(func(context.Context, agent.CompletionRequest) (agent.CompletionResponse, error) {
			os.Exit(23) // 故意跳过 defer，不能依赖优雅停机释放租约。
			return agent.CompletionResponse{}, nil
		})
		child := openTasks(t, path, m, reader)
		_, err := child.Ask(t.Context(), key, "进程中断")
		t.Fatal("子进程没有进入模型", err)
	}
	path := filepath.Join(t.TempDir(), "crash.sqlite")
	m := fake.New(done("第一轮"), done("恢复成功"))
	s := openTasks(t, path, m, reader)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if err := s.Create(ctx, key, shop, 15*time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ask(ctx, key, "完整问题"); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestSQLiteProcessExit$")
	cmd.Env = append(os.Environ(), childPath+"="+path)
	out, err := cmd.CombinedOutput()
	var status *exec.ExitError
	if !errors.As(err, &status) || status.ExitCode() != 23 {
		t.Fatalf("子进程 %v %s", err, out)
	}
	if _, err = s.Ask(ctx, key, "还没到期"); !errors.Is(err, ErrTaskBusy) {
		t.Fatal(err)
	}
	if _, err = s.db.ExecContext(ctx, "UPDATE af_tasks SET lease_until=unixepoch()-1"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Ask(ctx, key, "恢复"); err != nil {
		t.Fatal(err)
	}
	task, h := modelInput(t, m.Requests()[1])
	if len(h) != 3 || h[1].Content != "第一轮" || task.Goal != "完整问题" {
		t.Fatal(h)
	}
}

func TestSQLiteCommitFailureAndRetention(t *testing.T) {
	file := filepath.Join(t.TempDir(), "atomic.sqlite")
	reader, _ := fixture(t)
	m := fake.New(done("不能向用户报告成功"), done("完成"), done("新历史"))
	s := openTasks(t, file, m, reader)
	ctx := t.Context()
	key := TaskKey{"kael", "commit"}
	if err := s.Create(ctx, key, shop, 15*time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `CREATE TRIGGER fail_insert BEFORE INSERT ON af_turns BEGIN SELECT RAISE(ABORT, 'simulated write failure'); END`); err != nil {
		t.Fatal(err)
	}
	got, err := s.Ask(ctx, key, "写入故障")
	if err == nil || got.Proposal != "" {
		t.Fatal("写入失败不能返回成功", got, err)
	}
	if _, err = s.db.ExecContext(ctx, "DROP TRIGGER fail_insert"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Ask(ctx, key, "立即重试"); err != nil {
		t.Fatal(err)
	}
	task, h := modelInput(t, m.Requests()[1])
	if len(h) != 1 || task.GoalTurn != 0 {
		t.Fatal("回滚失败")
	}
	if _, err = s.db.ExecContext(ctx, "UPDATE af_turns SET created_at=0"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Ask(ctx, key, "过期后"); err != nil {
		t.Fatal(err)
	}
	task, h = modelInput(t, m.Requests()[2])
	if len(h) != 1 || task.GoalTurn != 0 || len(task.Observations) > 0 {
		t.Fatal("过期历史已读", err)
	}
	if _, err = s.db.ExecContext(ctx, "UPDATE af_tasks SET updated_at=0"); err != nil {
		t.Fatal(err)
	}
	reopened := openTasks(t, file, m, reader)
	if _, err := reopened.State(ctx, key); !errors.Is(err, ErrTaskUnavailable) {
		t.Fatal(err)
	}
	var n int
	if err = reopened.db.QueryRowContext(ctx, "SELECT count(*) FROM af_turns").Scan(&n); err != nil || n != 0 {
		t.Fatal("任务或历史过期未清理", n, err)
	}
	if err = reopened.Create(ctx, key, blog, 15*time.Minute); err != nil {
		t.Fatal(err)
	}
}

func TestSQLiteInvalidQuestionDoesNotReserveTurn(t *testing.T) {
	reader, _ := fixture(t)
	key := TaskKey{"kael", "api"}
	ctx := t.Context()
	s := openTasks(t, filepath.Join(t.TempDir(), "questions.sqlite"), fake.New(), reader)
	if err := s.Create(ctx, key, shop, 15*time.Minute); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"  ", strings.Repeat("查", 2001)} {
		if _, err := s.Ask(ctx, key, q); err == nil {
			t.Fatal("不能接受无效输入")
		}
	}
	if st, err := s.State(ctx, key); err != nil || st.Turns != 0 {
		t.Fatal(st, err)
	}
}
