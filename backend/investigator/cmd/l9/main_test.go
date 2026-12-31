package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/evals"
)

func invoke(t *testing.T, args ...string) (int, string) {
	t.Helper()
	var out bytes.Buffer
	code := run(t.Context(), args, &out, io.Discard)
	return code, out.String()
}

func TestOfflineCommands(t *testing.T) {
	code, text := invoke(t)
	for _, term := range []string{"direct", "adk", "16/16", "17/17", "10/10", "6/6", "已知小计"} {
		if code != 0 || !strings.Contains(text, term) {
			t.Fatal(code, text)
		}
	}
	code, data := invoke(t, "--json", "--repeat", "2", "--case", "counter")
	var results []evals.Result
	if code != 0 || json.Unmarshal([]byte(data), &results) != nil || len(results) != 2 || len(results[0].Rows) != 2 ||
		results[0].Summary.Tokens != 1680 || results[1].Rows[0].Opinion.Status != "off" {
		t.Fatal(code, data)
	}
	code, rows := invoke(t, "--jsonl", "--runtime", "adk")
	lines := strings.Split(strings.TrimSpace(rows), "\n")
	if code != 0 || len(lines) != 16 {
		t.Fatal(code, rows)
	}
	for _, line := range lines {
		if !json.Valid([]byte(line)) || strings.Contains(line, "demo/shop") || strings.Contains(line, "INJECT") || strings.Contains(line, "api-01") {
			t.Fatal(line)
		}
	}
	if code, s := invoke(t, "--case", "cancel"); code != 0 || !strings.Contains(s, "N/A") {
		t.Fatal(code, s)
	}
}

func TestExplainCitation(t *testing.T) {
	code, s := invoke(t, "--case", "counter", "--demo", "wrong-ref", "--runtime", "direct")
	for _, term := range []string{"db_timeout", "E005", "db_pool.not_rising", "error_signals.timeout", "2/3"} {
		if code != 3 || !strings.Contains(s, term) {
			t.Fatal(code, s)
		}
	}
}

func TestJudgeCannotRescueFailure(t *testing.T) {
	code, s := invoke(t, "--demo", "omit", "--case", "counter", "--runtime", "direct", "--judge", "demo")
	for _, term := range []string{"模拟裁判", "missing:db_timeout", "2/2", "2/3", "0/1"} {
		if code != 3 || !strings.Contains(s, term) {
			t.Fatal(code, s)
		}
	}
}

func TestLoopbackJudge(t *testing.T) {
	for _, bad := range []bool{false, true} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			if r.URL.Path != "/v1/chat/completions" || strings.Contains(string(b), "demo/shop") || strings.Contains(string(b), "lab-fast") ||
				strings.Contains(string(b), "PRIVATE_KEY") || strings.Contains(r.Header.Get("Authorization"), "PRIVATE_KEY") || strings.Contains(string(b), `"tools":`) {
				t.Error("unexpected request")
			}
			text := `{"clarity":2,"actionability":1}`
			if bad {
				text = `{"passed":true}`
			}
			w.Header().Set("Content-Type", "application/json")
			payload := map[string]any{"choices": []any{map[string]any{"index": 0, "finish_reason": "stop", "message": map[string]string{"role": "assistant", "content": text}}},
				"usage": map[string]int{"prompt_tokens": 80, "completion_tokens": 9, "total_tokens": 89}}
			_ = json.NewEncoder(w).Encode(payload)
		}))
		t.Setenv("OPENAI_API_KEY", "PRIVATE_KEY")
		code, s := invoke(t, "--case", "pool", "--runtime", "adk", "--judge", server.URL, "--judge-model", "local-test", "--json")
		server.Close()
		var data []evals.Result
		if json.Unmarshal([]byte(s), &data) != nil || len(data) != 1 || !data[0].Rows[0].Passed {
			t.Fatal(code, s)
		}
		v := data[0].Rows[0].Opinion
		if v.Tokens == nil || *v.Tokens != 89 || data[0].Summary.Tokens != 840 {
			t.Fatal(code, s)
		}
		if bad && (code != 4 || v.Status != "invalid") || !bad && (code != 0 || v.Status != "scored" || *v.Actionability != 1) {
			t.Fatal(code, s)
		}
	}
}

func TestInvalidInput(t *testing.T) {
	for _, args := range [][]string{
		{"--judge", "https://example.org", "--judge-model", "name"}, {"--judge", "http://10.0.0.1:8000", "--judge-model", "name"},
		{"--judge", "http://127.0.0.1:8080"}, {"--judge-model", "name"}, {"--json", "--jsonl"}, {"--runtime", "bad"},
		{"--case", "prod"}, {"--repeat", "0"}, {"--repeat", "11"}, {"--case", "gap", "--demo", "omit"}, {"prod/shop"}, {"--unknown"},
	} {
		if code, s := invoke(t, args...); code != 2 || s != "" {
			t.Fatal(args, code, s)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if code := run(ctx, nil, io.Discard, io.Discard); code != 130 {
		t.Fatal(code)
	}
	if code, s := invoke(t, "--help"); code != 0 || !strings.Contains(s, "--judge") {
		t.Fatal(code, s)
	}
}
