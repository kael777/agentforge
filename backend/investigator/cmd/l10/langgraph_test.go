package main

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
)

func pythonForTest(t *testing.T) string {
	t.Helper()
	py := defaultPython()
	if _, err := os.Stat(py); os.IsNotExist(err) && os.Getenv("AF_L10_PYTHON") == "" {
		t.Skip("LangGraph integration needs uv sync --project cmd/l10 --frozen or AF_L10_PYTHON")
	}
	return py
}

func TestLangGraph(t *testing.T) {
	p, err := newPython(t.Context(), pythonForTest(t))
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	testRoute(t, p.Drive)
	testDataset(t, "langgraph", p.Drive)
	testRoute(t, p.Drive)
}

func TestWorkerRejectsBadFrames(t *testing.T) {
	for _, reply := range []string{
		`{"run":2,"round":1,"node":"plan"}`,
		`{"run":1,"node":"plan","round":1,"args":"private"}`,
		`{"run":1,"node":"plan","node":"tools","round":1}`,
		`{"run":1,"node":"plan","round":1,"tools":["extra"]}`,
		`{"run":1,"node":"shell","round":1}`,
	} {
		script := "print('ready')\ninput()\nprint('" + reply + "')"
		p, err := startWorker(t.Context(), pythonForTest(t), script)
		if err != nil {
			t.Fatal(err)
		}
		err = p.Drive(t.Context(), func(inv.Step) (inv.Transition, error) { t.Fatal("unexpected call"); return inv.Transition{}, nil })
		p.Close()
		if err == nil {
			t.Fatal(reply)
		}
	}
}

func TestWorkerCancellation(t *testing.T) {
	p, err := startWorker(t.Context(), pythonForTest(t), "print('ready')\ninput()\ninput()")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err = p.Drive(ctx, func(inv.Step) (inv.Transition, error) { return inv.Transition{}, nil }); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
