package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/investigation"
)

func TestLessonTrace(t *testing.T) {
	var out bytes.Buffer
	if err := run(t.Context(), []string{"--case", "counter", "demo/shop"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Planning", "Reflection", "E001", "E005", "2 → 2", "weakened", "下一步"} {
		if !strings.Contains(out.String(), want) {
			t.Fatal(want, out.String())
		}
	}
}

func TestRoutingLesson(t *testing.T) {
	for _, tc := range []struct {
		args, verdict string
		success       bool
	}{
		{"--routing auto --case counter demo/shop", "weakened", true},
		{"--routing cycle demo/shop", "cycle", false},
		{"--routing auto --max-depth 1 demo/shop", "depth_limit", false},
		{"--routing auto --model-budget 2 demo/shop", "model_limit", false},
	} {
		var out bytes.Buffer
		err := run(t.Context(), strings.Fields(tc.args), &out)
		if (err == nil) != tc.success || !strings.Contains(out.String(), "L5.2") || !strings.Contains(out.String(), tc.verdict) || !strings.Contains(out.String(), "database") {
			t.Errorf("%s %v %s", tc.args, err, out.String())
		}
	}
}

func TestRoutingInvalidSettings(t *testing.T) {
	for _, arg := range []string{"--routing cloud", "--routing auto --max-depth 0", "--routing auto --max-depth 5", "--routing auto --model-budget 7", "--routing auto --model-budget 0", "--max-depth 1", "--routing cycle --case backup", "--routing auto --model-budget -1"} {
		var out bytes.Buffer
		if run(t.Context(), strings.Fields(arg+" demo/shop"), &out) == nil || out.Len() != 0 {
			t.Errorf("%s: %s", arg, out.String())
		}
	}
}

func TestSupervisorLesson(t *testing.T) {
	var out bytes.Buffer
	if err := run(t.Context(), []string{"--supervisor", "--case", "counter", "demo/shop"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Supervisor", "gateway", "database", "weakened", "E005"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %s in %s", want, out.String())
		}
	}
	out.Reset()
	if err := run(t.Context(), []string{"--supervisor", "--case", "429", "--json", "demo/shop"}, &out); err != nil {
		t.Fatal(err)
	}
	var report struct {
		Rounds []struct {
			Delegations []struct {
				Role       string
				EvidenceID string `json:"evidence_id"`
			}
		}
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Rounds) != 3 || len(report.Rounds[2].Delegations) != 1 {
		t.Fatal(out.String())
	}
	last := report.Rounds[2].Delegations[0]
	if last.Role != "application" || last.EvidenceID != "E004" {
		t.Fatal(last)
	}
}

func TestLessonJSON(t *testing.T) {
	for _, tc := range []struct {
		args    string
		verdict string
		calls   int
		failed  bool
	}{
		{"--case 429 demo/shop", "observed_429", 4, false},
		{"--case backup demo/shop", "stale", 1, false},
		{"--case backup demo/blog", "fresh", 1, false},
		{"--parallel 1 demo/blog", "no_signal", 3, false},
		{"--budget 3 demo/shop", "incomplete", 3, true},
		{"--case logs-down --strategy staged demo/shop", "inconclusive", 4, false},
		{"--case logs-down demo/shop", "inconclusive", 5, false},
	} {
		var out bytes.Buffer
		err := run(t.Context(), append([]string{"--json"}, strings.Fields(tc.args)...), &out)
		var r investigation.Report
		if (err != nil) != tc.failed || json.Unmarshal(out.Bytes(), &r) != nil || r.Conclusion.Verdict != tc.verdict || len(r.Evidence) != tc.calls {
			t.Fatalf("%s %v %s", tc.args, err, out.String())
		}
	}
}

func TestLessonRefusesUnknown(t *testing.T) {
	for _, args := range []string{"prod/shop", "demo/other", "--case live demo/shop", "--parallel 3 demo/shop", "--strategy remote demo/shop", "--budget 0 demo/shop", "--budget 6 demo/shop", "demo/shop demo/blog", ""} {
		var out bytes.Buffer
		if run(t.Context(), strings.Fields(args), &out) == nil || out.Len() != 0 {
			t.Errorf("%q: %s", args, out.String())
		}
	}
}
