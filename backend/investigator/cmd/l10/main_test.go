package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

func invoke(t *testing.T, args ...string) (int, string) {
	t.Helper()
	var out bytes.Buffer
	return run(t.Context(), args, &out, io.Discard), out.String()
}

func TestComparison(t *testing.T) {
	code, raw := invoke(t, "--python", pythonForTest(t), "--json", "--repeat", "2")
	var result comparison
	if code != 0 || json.Unmarshal([]byte(raw), &result) != nil || len(result.Runs) != 3 || len(result.Differences) != 0 {
		t.Fatal(code, raw[:min(len(raw), 400)])
	}
	ids := map[string]bool{}
	for _, r := range result.Runs {
		if len(r.Rows) != 32 || r.Summary.Tasks.Hit != 32 || r.Summary.Precision.Hit != 34 || r.Summary.Coverage.Hit != 34 {
			t.Fatal(r.Summary)
		}
		for _, row := range r.Rows {
			if ids[row.TraceID] || row.TraceID == "" {
				t.Fatal(row.TraceID)
			}
			ids[row.TraceID] = true
		}
	}
	for _, secret := range []string{"demo/shop", "api-01", "PRIVATE", "INJECT", "evidence_ids", "api_key"} {
		if strings.Contains(raw, secret) {
			t.Error(secret)
		}
	}
	before := result.Runs[0].Rows[0]
	after := result.Runs[1].Rows[0]
	if !equivalent(before, after) {
		t.Fatal("non-semantic differences")
	}
	after.Verdict = "changed"
	if equivalent(before, after) {
		t.Fatal("wrong verdict")
	}
	after = before
	after.Models++
	if equivalent(before, after) {
		t.Fatal("new cost")
	}
}

func TestCLI(t *testing.T) {
	for _, rt := range []string{"eino", "adk"} {
		code, s := invoke(t, "--runtime", rt, "--case", "counter")
		for _, term := range []string{rt, "3/3", "weakened", "plan", "tools", "db_pool", "review", "840"} {
			if code != 0 || !strings.Contains(s, term) {
				t.Fatal(code, s)
			}
		}
		code, s = invoke(t, "--runtime", rt, "--case", "counter", "--demo", "omit")
		if code != 3 || !strings.Contains(s, "missing:db_timeout") {
			t.Fatal(code, s)
		}
	}
	code, s := invoke(t, "--runtime", "adk", "--case", "cancel")
	if code != 0 || !strings.Contains(s, "N/A") {
		t.Fatal(code, s)
	}
	if code, _ := invoke(t, "--runtime", "langgraph", "--python", "missing-l10-python-interpreter"); code != 1 {
		t.Fatal(code)
	}
	for _, args := range [][]string{{"--runtime", "other"}, {"--case", "prod"}, {"--repeat", "0"}, {"--repeat", "11"}, {"--case", "backup", "--demo", "wrong-ref"}, {"--foo"}, {"prod/shop"}} {
		if code, s := invoke(t, args...); code != 2 || s != "" {
			t.Fatal(args, code, s)
		}
	}
	if code, s := invoke(t, "--help"); code != 0 || !strings.Contains(s, "--runtime") {
		t.Fatal(code, s)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if code := run(ctx, nil, io.Discard, io.Discard); code != 130 {
		t.Fatal(code)
	}
}
