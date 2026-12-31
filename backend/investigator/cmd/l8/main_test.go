package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/telemetry"
)

func TestLesson(t *testing.T) {
	for _, tc := range []struct {
		scene             string
		attempts, missing int
		tokens, cost      int64
		outcome           string
	}{
		{"counter", 4, 0, 840, 2880, "stop"},
		{"pool", 4, 0, 840, 2880, "stop"},
		{"429", 3, 0, 480, 960, "stop"},
		{"backup", 1, 0, 240, 640, "stop"},
		{"gap", 1, 0, 240, 640, "stop"},
		{"idle", 1, 0, 240, 640, "stop"},
		{"quiet", 2, 0, 360, 800, "stop"},
		{"logs-down", 4, 0, 840, 2880, "stop"},
		{"unknown", 4, 1, 600, 2240, "stop"},
		{"cycle", 3, 0, 600, 2240, "cycle"},
		{"tool-timeout", 3, 0, 600, 2240, "deadline"},
		{"retry", 2, 0, 1500, 2100, "stop"},
	} {
		t.Run(tc.scene, func(t *testing.T) {
			var out bytes.Buffer
			code := run(t.Context(), []string{"--case", tc.scene, "--json"}, nil, &out, io.Discard)
			v, err := telemetry.Replay(out.Bytes())
			if err != nil {
				t.Fatal(code, err, out.String())
			}
			b := v.Totals
			if (code == 0) != (tc.outcome == "stop") || v.Spans[0].Outcome != tc.outcome || b.Attempts != tc.attempts || b.Tokens != tc.tokens || b.MicroUSD != tc.cost || b.MissingUsage != tc.missing || b.Complete != (tc.missing == 0) {
				t.Fatalf("%v %+v", code, v)
			}
			for _, word := range []string{"demo/shop", "api-01", "gw-b", "prompt", "PRIVATE", "INJECT", "status_class", "thinking", "evidence_ids"} {
				if strings.Contains(out.String(), word) {
					t.Fatal(word)
				}
			}
			if tc.scene == "tool-timeout" {
				seen := false
				for _, s := range v.Spans {
					if s.Op == "tool" && s.Name == "db_pool" && s.Outcome == "deadline" {
						seen = true
					}
				}
				if !seen {
					t.Fatal("no timed out tool", v)
				}
			}
			if tc.scene == "retry" && (b.Retries != 1 || b.Failures != 1) {
				t.Fatal(b)
			}
		})
	}
}

func TestSaveAndOfflineReplay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trace.json")
	var live, replay bytes.Buffer
	if n := run(t.Context(), []string{"--save", path}, nil, &live, io.Discard); n != 0 {
		t.Fatal(n)
	}
	original, err := os.ReadFile(path)
	if err != nil || !json.Valid(original) {
		t.Fatal(err)
	}
	if n := run(t.Context(), []string{"replay", path}, nil, &replay, io.Discard); n != 0 || live.String() != replay.String() {
		t.Fatal(n, live.String(), replay.String())
	}
	for _, word := range []string{"db_pool", "lab-reasoning", "C003", "0.002880", "840", "Trace"} {
		if !strings.Contains(live.String(), word) {
			t.Fatal(live.String())
		}
	}
	if n := run(t.Context(), []string{"--save", path}, nil, io.Discard, io.Discard); n != 1 {
		t.Fatal(n)
	}
	again, _ := os.ReadFile(path)
	if !bytes.Equal(original, again) {
		t.Fatal("overwrote existing trace")
	}
	if err := os.WriteFile(path, []byte("PRIVATE"), 0600); err != nil {
		t.Fatal(err)
	}
	var bad bytes.Buffer
	if n := run(t.Context(), []string{"replay", path}, nil, &bad, &bad); n != 1 || strings.Contains(bad.String(), "PRIVATE") {
		t.Fatal(n, bad.String())
	}
}

func TestApprovalIsExplicitAndSharesTrace(t *testing.T) {
	var out, terminal bytes.Buffer
	code := run(t.Context(), []string{"--json", "--review", "drift"}, strings.NewReader("reject\n"), &out, &terminal)
	v, err := telemetry.Replay(out.Bytes())
	if code != 3 || err != nil || v.Spans[0].Outcome != "human_rejected" || v.Totals.Attempts != 4 || !strings.Contains(terminal.String(), "approve ") {
		t.Fatal(code, v, err, terminal.String())
	}
	if strings.Contains(out.String(), "api-02") || !strings.Contains(out.String(), `"approval"`) {
		t.Fatal("approval trace")
	}
}

func TestFailClosed(t *testing.T) {
	for _, args := range [][]string{{"--case", "prod"}, {"--review", "approve"}, {"--case", "retry", "--review", "ok"}, {"replay"}, {"--approve"}} {
		if n := run(t.Context(), args, nil, io.Discard, io.Discard); n != 2 {
			t.Fatal(args, n)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if n := run(ctx, nil, nil, io.Discard, io.Discard); n != 130 {
		t.Fatal(n)
	}
}

type terminalAnswer struct{ output *bytes.Buffer }

func (a terminalAnswer) Read(p []byte) (int, error) {
	_, rest, ok := strings.Cut(a.output.String(), "ID=")
	if !ok {
		return 0, io.EOF
	}
	id, _, _ := strings.Cut(rest, "\n")
	return copy(p, "approve "+id+"\n"), io.EOF
}

func TestApprovedReviewRecordsRecheckWithoutStoringApprovalID(t *testing.T) {
	for _, mode := range []string{"ok", "drift"} {
		var out, term bytes.Buffer
		code := run(t.Context(), []string{"--review", mode, "--json"}, terminalAnswer{&term}, &out, &term)
		view, err := telemetry.Replay(out.Bytes())
		if err != nil || (code == 0) != (mode == "ok") {
			t.Fatal(err, code, out.String())
		}
		_, rest, _ := strings.Cut(term.String(), "ID=")
		id, _, _ := strings.Cut(rest, "\n")
		if id == "" || strings.Contains(out.String(), id) {
			t.Fatal("approval isolation")
		}
		var approval, preflight telemetry.Span
		for _, s := range view.Spans {
			if s.Op == "approval" {
				approval = s
			}
			if s.Op == "preflight" {
				preflight = s
			}
		}
		want := "ok"
		if mode == "drift" {
			want = "below_min_ready"
		}
		if approval.ID == "" || preflight.ParentID != approval.ID || preflight.Outcome != want || view.Totals.Attempts != 4 {
			t.Fatal(view)
		}
	}
}
