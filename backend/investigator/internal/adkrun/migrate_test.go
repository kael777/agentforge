package adkrun

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/memory"
)

type migrationModel struct {
	otherSpace
	calls int
	fail  bool
	after func()
}

func (m *migrationModel) Embed(ctx context.Context, q string) ([]float64, error) {
	m.calls++
	if m.fail {
		return nil, errors.New("model unavailable")
	}
	if m.after != nil {
		m.after()
	}
	if !strings.Contains(q, "次请求") {
		return nil, errors.New("expected grounded summary")
	}
	return []float64{1, 1, 0, 0, 0}, ctx.Err()
}

func TestStageThenAtomicCutover(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "move.sqlite")
	p := &testProjection{}
	old := indexLab(t, path, p, nil)
	model := &migrationModel{}
	next := indexLab(t, path, p, model)
	a, b, c := TaskKey{"kael", "one"}, TaskKey{"kael", "two"}, TaskKey{"kael", "three"}
	shareForTest(t, old, a)
	shareForTest(t, old, b)
	dst := TaskKey{"kael", "review"}
	if err := old.Create(ctx, dst, shop, 15*time.Minute); err != nil {
		t.Fatal(err)
	}
	if n, err := old.Sync(ctx, 32); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if n, err := next.Stage(ctx, "kael", 1); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if _, err := next.Remember(ctx, b); !errors.Is(err, ErrInactiveSpace) {
		t.Fatal("staging client bypassed cutover", err)
	}
	if n, err := next.Activate(ctx, "kael"); n != 0 || !errors.Is(err, ErrStageIncomplete) {
		t.Fatal("partial switch", n, err)
	}
	if hits, err := old.Recall(ctx, dst, "5xx"); err != nil || len(hits) != 2 {
		t.Fatal("old view lost", hits, err)
	}
	if n, err := old.Pending(ctx); err != nil || n != 0 {
		t.Fatal("queued during staging", n, err)
	}
	next.Close()
	next = indexLab(t, path, p, model)
	model.fail = true
	if _, err := next.Stage(ctx, "kael", 10); err == nil {
		t.Fatal("model error ignored")
	}
	model.fail = false
	if n, err := next.Stage(ctx, "kael", 10); err != nil || n != 1 || model.calls != 3 {
		t.Fatal(n, err, model.calls)
	}
	if n, err := next.Stage(ctx, "kael", 10); err != nil || n != 0 || model.calls != 3 {
		t.Fatal("duplicated work", n, err)
	}
	shareForTest(t, old, c)
	if _, err := next.Activate(ctx, "kael"); !errors.Is(err, ErrStageIncomplete) {
		t.Fatal("concurrent share", err)
	}
	if err := old.Forget(ctx, b); err != nil {
		t.Fatal(err)
	}
	if n, err := next.Stage(ctx, "kael", 10); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if n, err := next.Activate(ctx, "kael"); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if _, err := old.Remember(ctx, a); !errors.Is(err, ErrInactiveSpace) {
		t.Fatal("stale writer", err)
	}
	if _, err := old.Recall(ctx, dst, "5xx"); !errors.Is(err, ErrInactiveSpace) {
		t.Fatal("stale reader", err)
	}
	if _, err := old.Ask(ctx, dst, "查 5xx"); !errors.Is(err, ErrInactiveSpace) {
		t.Fatal(err)
	}
	if st, err := old.State(ctx, dst); err != nil || st.Turns != 0 {
		t.Fatal("inactive client consumed a turn", st, err)
	}
	if n, err := next.Sync(ctx, 32); err != nil || n != 3 {
		t.Fatal(n, err)
	}
	before := model.calls
	if n, err := next.Remember(ctx, a); err != nil || n != 1 || model.calls != before {
		t.Fatal("unnecessary embedding", n, err, model.calls)
	}
	if n, err := next.Pending(ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if n, err := old.Stage(ctx, "kael", 10); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if n, err := old.Activate(ctx, "kael"); err != nil || n != 2 {
		t.Fatal("reverse migration", n, err)
	}
	if hits, err := old.Recall(ctx, dst, "5xx"); err != nil || len(hits) != 2 {
		t.Fatal(hits, err)
	}
}

func TestMigrationRechecksForgetAndOwner(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "forget.sqlite")
	p := &testProjection{}
	old := indexLab(t, path, p, memory.Metrics{})
	a := TaskKey{"kael", "incident"}
	shareForTest(t, old, a)
	model := &migrationModel{after: func() {
		if err := old.Forget(ctx, a); err != nil {
			t.Fatal(err)
		}
	}}
	next := indexLab(t, path, p, model)
	if n, err := next.Stage(ctx, "alice", 10); err != nil || n != 0 || model.calls != 0 {
		t.Fatal(n, err)
	}
	if n, err := next.Stage(ctx, "kael", 10); err != nil || n != 0 {
		t.Fatal("late embedding", n, err)
	}
	if _, err := next.Activate(ctx, "kael"); !errors.Is(err, ErrNoObservation) {
		t.Fatal(err)
	}
	if n, err := next.Sync(ctx, 10); err != nil || n != 1 || !p.last.Deleted {
		t.Fatal(n, err)
	}
	if err := next.checkSpace(ctx, "kael", true); err != nil {
		t.Fatal("no memories left but old space stays locked", err)
	}
}

func TestMixedLegacyReadDuringStage(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "mixed.sqlite")
	p := &testProjection{}
	old := indexLab(t, path, p, nil)
	next := indexLab(t, path, p, otherSpace{})
	a, b := TaskKey{"kael", "first"}, TaskKey{"kael", "second"}
	shareForTest(t, old, a)
	shareForTest(t, next, b)
	if n, err := next.Stage(ctx, "kael", 1); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if hits, err := old.Recall(ctx, b, "5xx"); err != nil || len(hits) != 1 || hits[0].TaskID != a.TaskID {
		t.Fatal("lost old view", hits, err)
	}
	if _, err := next.Remember(ctx, a); !errors.Is(err, ErrInactiveSpace) {
		t.Fatal(err)
	}
	if n, err := next.Activate(ctx, "kael"); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
