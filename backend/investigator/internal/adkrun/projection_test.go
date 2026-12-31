package adkrun

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
	"github.com/kael777/agentforge/backend/investigator/internal/memory"
	"github.com/kael777/agentforge/backend/investigator/internal/vectorstore"
)

// 在两个数据库的提交之间插入故障，或在查询进行中从另一连接撤回。
type testProjection struct {
	last              vectorstore.Change
	writeErr          error
	readErr           error
	onApply, onSearch func()
	reads             int
}

func (p *testProjection) Apply(_ context.Context, c vectorstore.Change) error {
	p.last = c
	if p.onApply != nil {
		p.onApply()
	}
	return p.writeErr
}

func (p *testProjection) Nearest(_ context.Context, space string, refs []vectorstore.Ref, v []float64, k int) ([]memory.Neighbor, error) {
	p.reads++
	if p.readErr != nil {
		return nil, p.readErr
	}
	if p.onSearch != nil {
		p.onSearch()
	}
	if len(refs) != 1 || refs[0] != p.last.Ref || p.last.Deleted || space != p.last.Space {
		return nil, vectorstore.ErrIncomplete
	}
	score, _ := memory.Cosine(p.last.Vector, v)
	return []memory.Neighbor{{Index: 0, Score: score}}, nil
}

func TestSQLiteProjection(t *testing.T) {
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), "memory.sqlite")
	reader, _ := fixture(t)
	model := fake.New(ask(call("c1", "http_overview")), done("完成"))
	a, b := TaskKey{"kael", "incident"}, TaskKey{"kael", "review"}
	legacy := openTasks(t, file, model, reader)
	for _, k := range []TaskKey{a, b} {
		if err := legacy.Create(ctx, k, shop, 15*time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := legacy.Ask(ctx, a, "查 5xx"); err != nil {
		t.Fatal(err)
	}
	remember := func(s *SQLiteTasks) {
		t.Helper()
		if n, err := s.Remember(ctx, a); err != nil || n != 1 {
			t.Fatal(n, err)
		}
	}
	remember(legacy)
	p := &testProjection{}
	open := func() *SQLiteTasks {
		s, err := OpenSQLiteTasks(ctx, file, model, "offline", reader, permit, WithProjection(p))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	s := open()
	sync := func(want int) {
		t.Helper()
		if n, err := s.Sync(ctx, 32); err != nil || n != want {
			t.Fatalf("sync got %d %v want %d", n, err, want)
		}
	}
	recall := func(want string) {
		t.Helper()
		hits, err := s.Recall(ctx, b, "5xx")
		if err != nil {
			t.Fatal(err)
		}
		if want == "" {
			if len(hits) > 0 {
				t.Fatal("leaked", hits)
			}
		} else if len(hits) != 1 || hits[0].Index != want || hits[0].Fact.EvidenceID != "E001" {
			t.Fatal("expected "+want, hits)
		}
	}
	// 开启投影前的旧资料要补录。模拟 PG 已写成功但确认丢失。
	recall("SQLite")
	p.writeErr = errors.New("lost ACK")
	if n, err := s.Sync(ctx, 32); n != 0 || !errors.Is(err, p.writeErr) {
		t.Fatal(n, err)
	}
	first := p.last.Ref
	s.Close()
	s = open()
	p.writeErr = nil
	sync(1)
	if p.last.Ref != first || first.ID == "" {
		t.Fatal("retried a different revision")
	}
	remember(s)
	sync(0)
	recall("pgvector")
	// 索引丢失，仍可从原始记录检索并重建。
	p.last = vectorstore.Change{}
	recall("SQLite")
	if err := s.QueueRebuild(ctx); err != nil {
		t.Fatal(err)
	}
	sync(1)
	recall("pgvector")
	if p.last.ID != first.ID || p.last.Version <= first.Version {
		t.Fatal(p.last)
	}
	// 撤回发生在向量检索与交付之间。旧进程没有配置 PG，持久化触发器仍生效。
	p.onSearch = func() {
		if err := legacy.Forget(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	recall("")
	p.onSearch = nil
	recall("")
	sync(1)
	if !p.last.Deleted || len(p.last.Vector) > 0 {
		t.Fatal(p.last)
	}
	remember(s)
	// SQLite 生成新版本后旧投递不能清除该版本的待办。
	p.onApply = func() {
		if err := legacy.Forget(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	sync(0)
	p.onApply = nil
	sync(1)
	if !p.last.Deleted {
		t.Fatal(p.last)
	}
	recall("")
	remember(s)
	sync(1)
	if _, err := legacy.db.ExecContext(ctx, "UPDATE af_turns SET created_at=0"); err != nil {
		t.Fatal(err)
	}
	recall("")
	sync(1)
	if !p.last.Deleted {
		t.Fatal("missing expiry tombstone")
	}
	sync(0)
}

func TestOutboxRollsBackWithMemory(t *testing.T) {
	ctx := t.Context()
	reader, _ := fixture(t)
	s, err := OpenSQLiteTasks(ctx, filepath.Join(t.TempDir(), "tx.sqlite"), fake.New(ask(call("c", "http_overview")), done("ok")), "offline", reader, permit, WithProjection(&testProjection{}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	a := TaskKey{"kael", "incident"}
	if err := s.Create(ctx, a, shop, 15*time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ask(ctx, a, "查 5xx"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `CREATE TRIGGER fail_outbox BEFORE INSERT ON af_vector_state
        BEGIN SELECT RAISE(ABORT,'failed outbox'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Remember(ctx, a); err == nil {
		t.Fatal("expected transaction failure")
	}
	var n int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM af_memories").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestForgetWhileEmbedding(t *testing.T) {
	ctx := t.Context()
	reader, _ := fixture(t)
	file := filepath.Join(t.TempDir(), "concurrent.sqlite")
	model := fake.New(ask(call("c1", "http_overview")), done("done"))
	embed := &afterEmbedding{}
	s, err := OpenSQLiteTasks(ctx, file, model, "offline", reader, permit, WithEmbedder(embed), WithProjection(&testProjection{}))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	other := openTasks(t, file, model, reader)
	a := TaskKey{"kael", "incident"}
	if err := s.Create(ctx, a, shop, 15*time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ask(ctx, a, "查 5xx"); err != nil {
		t.Fatal(err)
	}
	embed.after = func() {
		if err := other.Forget(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Remember(ctx, a); !errors.Is(err, ErrTaskBusy) {
		t.Fatal("late share must not undo forget", err)
	}
	if n, err := s.Pending(ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	embed.after = nil
	if n, err := s.Remember(ctx, a); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

type otherSpace struct{ memory.Metrics }

func (otherSpace) Space() string { return "same-dimension-other-model" }

func TestProjectionModelAndOutage(t *testing.T) {
	ctx := t.Context()
	reader, _ := fixture(t)
	file := filepath.Join(t.TempDir(), "model.sqlite")
	model := fake.New(ask(call("c1", "http_overview")), done("done"))
	p := &testProjection{}
	open := func(e memory.Embedder) *SQLiteTasks {
		s, err := OpenSQLiteTasks(ctx, file, model, "offline", reader, permit, WithEmbedder(e), WithProjection(p))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	old, next := open(memory.Metrics{}), open(otherSpace{})
	a, b := TaskKey{"kael", "incident"}, TaskKey{"kael", "review"}
	for _, key := range []TaskKey{a, b} {
		if err := old.Create(ctx, key, shop, 15*time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := old.Ask(ctx, a, "查 5xx"); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Remember(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Sync(ctx, 1); err != nil {
		t.Fatal(err)
	}
	first := p.last
	if hits, err := next.Recall(ctx, b, "5xx"); err != nil || len(hits) != 0 || p.reads != 0 {
		t.Fatal("mixed model", hits, err)
	}
	if _, err := next.Remember(ctx, a); err != nil {
		t.Fatal(err)
	}
	if hits, err := old.Recall(ctx, b, "5xx"); err != nil || len(hits) != 0 {
		t.Fatal(hits, err)
	}
	if hits, err := next.Recall(ctx, b, "5xx"); err != nil || len(hits) != 1 || hits[0].Index != "SQLite" {
		t.Fatal(hits, err)
	}
	if n, err := next.Sync(ctx, 1); err != nil || n != 1 || p.last.Version <= first.Version || p.last.Space == first.Space {
		t.Fatal(n, err)
	}
	p.readErr = errors.New("disconnected")
	if hits, err := next.Recall(ctx, b, "5xx"); err != nil || len(hits) != 1 || hits[0].Index != "SQLite" {
		t.Fatal(hits, err)
	}
}
