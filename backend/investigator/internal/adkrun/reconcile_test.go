package adkrun

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/vectorstore"
)

type drifting struct {
	testProjection
	cause vectorstore.Drift
	after func()
}

func (p *drifting) Compare(_ context.Context, items []vectorstore.Change) ([]vectorstore.Drift, error) {
	if p.after != nil {
		p.after()
	}
	out := make([]vectorstore.Drift, len(items))
	if len(out) > 0 {
		out[0] = p.cause
	}
	return out, nil
}

func TestReconcileOnlyChanged(t *testing.T) {
	ctx := t.Context()
	p := &drifting{}
	s := indexLab(t, filepath.Join(t.TempDir(), "diff.sqlite"), p, nil)
	a := TaskKey{"kael", "a"}
	shareForTest(t, s, a)
	shareForTest(t, s, TaskKey{"kael", "b"})
	if n, err := s.Sync(ctx, 10); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	p.cause = vectorstore.Missing
	r, err := s.Reconcile(ctx, false)
	if err != nil || r.Checked != 2 || r.Missing != 1 || r.Queued != 0 {
		t.Fatal(r, err)
	}
	if n, _ := s.Pending(ctx); n != 0 {
		t.Fatal("dry run mutated queue")
	}
	p.cause = vectorstore.Ahead
	if r, err = s.Reconcile(ctx, true); err != nil || r.Ahead != 1 || r.Queued != 0 {
		t.Fatal(r, err)
	}
	p.cause = vectorstore.Changed
	if r, err = s.Reconcile(ctx, true); err != nil || r.Queued != 1 {
		t.Fatal(r, err)
	}
	if n, err := s.Sync(ctx, 10); err != nil || n != 1 || p.last.Version != 2 {
		t.Fatal(n, err)
	}
	p.after = func() {
		if err := s.Forget(ctx, a); err != nil {
			t.Fatal(err)
		}
	}
	if r, err = s.Reconcile(ctx, true); err != nil || r.Queued != 0 {
		t.Fatal("stale repair", r, err)
	}
	if n, err := s.Sync(ctx, 10); err != nil || n != 1 || !p.last.Deleted {
		t.Fatal(n, err)
	}
}

// 一页全是无效向量时仍须继续下一页。浮点数合法也可能超出 pgvector 可存的范围。
func TestReconcilePaging(t *testing.T) {
	ctx := t.Context()
	p := &drifting{}
	s := indexLab(t, filepath.Join(t.TempDir(), "pages.sqlite"), p, nil)
	shareForTest(t, s, TaskKey{"kael", "source"})
	if _, err := s.db.Exec(`WITH RECURSIVE seq(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i<65)
        INSERT INTO af_memories SELECT session_id,turn, 'extra'||seq.i, evidence_id,space,vector FROM af_memories,seq;
        UPDATE af_memories SET vector='[1e80]' WHERE rowid<=64;
        UPDATE af_vector_state SET pending=0`); err != nil {
		t.Fatal(err)
	}
	r, err := s.Reconcile(ctx, false)
	if err != nil || r.Invalid != 64 || r.Checked != 2 {
		t.Fatal(r, err)
	}
}
