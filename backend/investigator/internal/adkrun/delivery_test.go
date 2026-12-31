package adkrun

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
	"github.com/kael777/agentforge/backend/investigator/internal/memory"
	"github.com/kael777/agentforge/backend/investigator/internal/vectorstore"
)

func indexLab(t *testing.T, file string, p vectorstore.Projection, e memory.Embedder) *SQLiteTasks {
	t.Helper()
	reader, _ := fixture(t)
	model := fake.New(ask(call("c1", "http_overview")), done("done"), ask(call("c2", "http_overview")), done("done"), ask(call("c3", "http_overview")), done("done"))
	s, err := OpenSQLiteTasks(t.Context(), file, model, "offline", reader, permit, WithProjection(p), WithEmbedder(e))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func shareForTest(t *testing.T, s *SQLiteTasks, k TaskKey) {
	t.Helper()
	ctx := t.Context()
	if err := s.Create(ctx, k, shop, 15*time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ask(ctx, k, "查 5xx"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Remember(ctx, k); err != nil {
		t.Fatal(err)
	}
}

func TestDeadLetterIsolation(t *testing.T) {
	file := filepath.Join(t.TempDir(), "dlq.sqlite")
	ctx := t.Context()
	p := &testProjection{}
	db := indexLab(t, file, p, nil)
	a, b := TaskKey{"kael", "bad"}, TaskKey{"kael", "good"}
	shareForTest(t, db, a)
	shareForTest(t, db, b)
	if _, err := db.db.Exec("UPDATE af_memories SET vector='broken' WHERE session_id=(SELECT id FROM af_tasks WHERE task_id='bad')"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		n, err := db.Sync(ctx, 32)
		if err == nil || i == 0 && n != 1 || i > 0 && n != 0 {
			t.Fatal("bad row blocked healthy change", n, err)
		}
	}
	db.Close()
	db = indexLab(t, file, p, nil)
	if n, err := db.Pending(ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	dead, err := db.DeadLetters(ctx)
	if err != nil || len(dead) != 1 || dead[0].Attempts != 3 || dead[0].Kind != "invalid_vector" {
		t.Fatal(dead, err)
	}
	if err := db.Redrive(ctx, dead[0].ID, dead[0].Version+1); err == nil {
		t.Error("wrong version")
	}
	if err := db.Redrive(ctx, dead[0].ID, dead[0].Version); err != nil {
		t.Fatal(err)
	}
	if n, err := db.Pending(ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	for range 3 {
		if _, err := db.Sync(ctx, 1); err == nil {
			t.Fatal("failure expected")
		}
	}
	// A delete must supersede the poison version without operator intervention.
	if err := db.Forget(ctx, a); err != nil {
		t.Fatal(err)
	}
	if n, err := db.Sync(ctx, 32); err != nil || n != 1 || !p.last.Deleted {
		t.Fatal(n, err, p.last)
	}
	if dead, err := db.DeadLetters(ctx); err != nil || len(dead) != 0 {
		t.Fatal(dead, err)
	}
}

func TestDeliveryLeaseAndOutage(t *testing.T) {
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), "lease.sqlite")
	p := &testProjection{writeErr: vectorstore.ErrUnavailable}
	a, b := indexLab(t, file, p, nil), indexLab(t, file, &testProjection{}, nil)
	shareForTest(t, a, TaskKey{"kael", "incident"})
	for range 4 {
		if _, err := a.Sync(ctx, 1); !errors.Is(err, vectorstore.ErrUnavailable) {
			t.Fatal(err)
		}
	}
	if dead, err := a.DeadLetters(ctx); err != nil || len(dead) != 0 {
		t.Fatal(dead, err)
	}
	p.writeErr = nil
	p.onApply = func() {
		if n, err := b.Sync(ctx, 1); err != nil || n != 0 {
			t.Fatal("duplicate worker", n, err)
		}
		if _, err := b.db.Exec("UPDATE af_index_delivery SET lease_until=0"); err != nil {
			t.Fatal(err)
		}
		if n, err := b.Sync(ctx, 1); err != nil || n != 1 {
			t.Fatal("expired lease", n, err)
		}
	}
	if n, err := a.Sync(ctx, 1); err != nil || n != 0 {
		t.Fatal("late ack", n, err)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := a.Sync(cancelCtx, 1); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

// 用真正的子进程领取任务并在确认前退出，避免把进程内互斥误当成跨进程保护。
func TestIndexWorkerCrash(t *testing.T) {
	const env = "AF_TEST_L49_WORKER_DB"
	if file := os.Getenv(env); file != "" {
		child := indexLab(t, file, &testProjection{onApply: func() { os.Exit(29) }}, nil)
		_, err := child.Sync(t.Context(), 1)
		t.Fatal("child did not reach delivery", err)
	}
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), "worker.sqlite")
	p := &testProjection{}
	parent := indexLab(t, file, p, nil)
	shareForTest(t, parent, TaskKey{"kael", "incident"})
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.CommandContext(ctx, self, "-test.run=^TestIndexWorkerCrash$")
	child.Env = append(os.Environ(), env+"="+file)
	output, err := child.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 29 {
		t.Fatalf("child: %v %s", err, output)
	}
	if n, err := parent.Sync(ctx, 1); n != 0 || err != nil {
		t.Fatal("unexpired lease", n, err)
	}
	if _, err := parent.db.Exec("UPDATE af_index_delivery SET lease_until=unixepoch()-1"); err != nil {
		t.Fatal(err)
	}
	if n, err := parent.Sync(ctx, 1); n != 1 || err != nil || p.last.Version != 1 {
		t.Fatal("failed recovery", n, err, p.last)
	}
}
