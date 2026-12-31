package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/chat"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
	"github.com/kael777/agentforge/backend/investigator/internal/evals"
)

func invoke(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, diag bytes.Buffer
	code := run(t.Context(), args, &out, &diag)
	return code, out.String(), diag.String()
}

func TestFullExperiment(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "PRIVATE")
	t.Setenv("DEEPSEEK_API_KEY", "PRIVATE")
	code, raw, diag := invoke(t, "--json", "--repeat", "2")
	var result experiment
	if code != 0 || json.Unmarshal([]byte(raw), &result) != nil || !result.Complete || result.Mode != "loopback" || len(result.Sides) != 2 || len(result.Controls) != 12 {
		t.Fatal(code, diag, raw[:min(len(raw), 450)])
	}
	seen := map[string]bool{}
	for _, g := range result.Controls {
		if !g.Passed {
			t.Fatal(g)
		}
	}
	for _, s := range result.Sides {
		if len(s.Trials) != 20 || s.Tasks != (evals.Ratio{Hit: 20, Total: 20}) || s.Facts != (evals.Ratio{Hit: 34, Total: 34}) ||
			s.Coverage != s.Facts || s.Calls != 60 || s.Tools != 62 || s.Tokens != 9600 || s.Missing != 0 {
			t.Fatalf("%s %+v %+v %d calls", s.Model, s.Tasks, s.Facts, s.Calls)
		}
		for _, r := range s.Trials {
			if !r.Passed || r.TraceID == "" || seen[r.TraceID] || len(r.Statements) == 0 || r.Calls > 6 {
				t.Fatal(r)
			}
			seen[r.TraceID] = true
		}
	}
	if len(result.Differences) != 0 {
		t.Fatal(result.Differences)
	}
	for _, secret := range []string{"PRIVATE", "INJECT", "demo/shop", "api-01", "gw-b", "Bearer ", "prompt_tokens", "reasoning_content"} {
		if strings.Contains(raw, secret) {
			t.Fatal("leak", secret)
		}
	}
}

func TestCaseOutputAndRejection(t *testing.T) {
	code, s, diag := invoke(t, "--case", "counter")
	for _, term := range []string{"本机", "deepseek-flash", "gpt-4.1-mini", "weakened", "error_signals", "db_pool", "E005", "连接池", "3/3"} {
		if code != 0 || !strings.Contains(s, term) {
			t.Fatal(code, s, diag)
		}
	}
	for _, args := range [][]string{{"--case", "prod"}, {"--provider", "other"}, {"--live"}, {"--live", "--case", "all", "--max-calls", "6"}, {"--repeat", "0"}, {"--repeat", "4"}, {"--case", "forged"}, {"prod/shop"}, {"--live", "--provider", "openai", "--case", "counter", "--max-calls", "5"}} {
		if code, s, _ := invoke(t, args...); code != 2 || s != "" {
			t.Fatal(args, code, s)
		}
	}
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("DEEPSEEK_API_KEY", "")
	for _, provider := range []string{"both", "deepseek", "openai"} {
		code, _, diag := invoke(t, "--live", "--case", "counter", "--provider", provider, "--max-calls", "6")
		if code != 1 || !strings.Contains(diag, "API_KEY") {
			t.Fatal(code, diag)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if run(ctx, nil, io.Discard, io.Discard) != 130 {
		t.Fatal("cancelled")
	}
}

func TestSamePromptsNoLabels(t *testing.T) {
	data, _ := evals.Load()
	var all [][][]agent.Message
	for _, v := range []chat.Vendor{chat.DeepSeek, chat.OpenAI} {
		var history [][]agent.Message
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			var wire struct {
				Messages []agent.Message `json:"messages"`
			}
			if json.Unmarshal(b, &wire) != nil || len(wire.Messages) != 2 {
				t.Error("wire")
				return
			}
			for _, secret := range []string{"demo/shop", "api-01", "demo/blog", "counter", "weakened", "lab-", "INJECT", "expected_stop", "case_id", "gw-a"} {
				if strings.Contains(wire.Messages[1].Content, secret) {
					t.Error("label leaked", secret)
				}
			}
			history = append(history, wire.Messages)
			r.Body = io.NopCloser(bytes.NewReader(b))
			simulator(v).ServeHTTP(w, r)
		}))
		p, err := chat.NewLocal(v, srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		m := &meter{provider: p.JSONMode(), remaining: 6}
		c := data.Cases[1]
		item := investigate(t.Context(), data, c, 1, model(v), m)
		srv.Close()
		if !item.Passed || len(history) != 4 || item.Calls != 4 || item.Tools != 5 || item.Verdict != "weakened" || m.remaining != 2 {
			t.Fatal(item)
		}
		all = append(all, history)
	}
	if !reflect.DeepEqual(all[0], all[1]) {
		t.Fatal("different messages")
	}
}

func TestHostRejectsInvalidPlanAndPreservesUsage(t *testing.T) {
	data, _ := evals.Load()
	for _, raw := range []string{
		`{"hypothesis":"baseline","steps":["restart"]}`,
		`{"hypothesis":"baseline","steps":["http_overview","http_overview"]}`,
		`{"hypothesis":"baseline","steps":["scrape_status"],"target":"prod"}`,
		`{"hypothesis":"baseline","steps":["http_overview"],"steps":["db_pool"]}`,
	} {
		reply := agent.CompletionResponse{Message: agent.Message{Role: agent.RoleAssistant, Content: raw}, FinishReason: agent.FinishReasonStop, UsageKnown: true, Usage: agent.TokenUsage{InputTokens: 21, OutputTokens: 4, TotalTokens: 25}}
		m := &meter{provider: fake.New(fake.Reply(reply)), remaining: 6}
		item := investigate(t.Context(), data, data.Cases[0], 1, "sample", m)
		if item.Passed || item.Calls != 1 || item.Tools != 0 || item.Tokens != 25 || !slices.Contains(item.Issues, "wrong_stop") {
			t.Fatal(item)
		}
	}
}

func TestBudgetAndNetworkErrors(t *testing.T) {
	model := fake.New(fake.Fail(errors.New("PRIVATE")))
	m := &meter{provider: model, remaining: 1}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.Complete(ctx, agent.CompletionRequest{}); err == nil || m.remaining != 1 {
		t.Fatal(err)
	}
	data, _ := evals.Load()
	item := investigate(t.Context(), data, data.Cases[0], 1, "test", m)
	if item.Passed || item.Missing != 1 || item.Calls != 1 || m.remaining != 0 || m.failure != "provider_error" {
		t.Fatal(item, m)
	}
	if _, err := m.Complete(t.Context(), agent.CompletionRequest{}); err == nil || len(model.Requests()) != 1 {
		t.Fatal(err)
	}
	b, _ := json.Marshal(item)
	if strings.Contains(string(b), "PRIVATE") {
		t.Fatal("provider error leaked")
	}
}
