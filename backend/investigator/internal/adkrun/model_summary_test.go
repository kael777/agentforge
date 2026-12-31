package adkrun

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
)

func TestModelSummarizerSharesBudget(t *testing.T) {
	for _, valid := range []bool{true, false} {
		reader, _ := fixture(t)
		answer := done("回答")
		answer.Response.UsageKnown = true
		answer.Response.Usage.TotalTokens = 20
		model := fake.New(answer, answer, answer, answer, answer, answer)
		selection := done(`{"through":1,"facts":[],"hypotheses":[1]}`)
		if !valid {
			selection = done(`{"through":1,"facts":[],"hypotheses":[99]}`)
		}
		selection.Response.UsageKnown = true
		selection.Response.Usage.TotalTokens = 8
		opts := SummaryOptions{Summarizer: ModelSummarizer{Model: fake.New(selection), Name: "summary"}}
		tasks := NewTasks(model, "offline", reader, permit, WithSummary(opts))
		key := TaskKey{"kael", "budget"}
		create(t, tasks, key, shop)
		for _, q := range []string{"假设：网络拥塞", "二", "三", "四", "五"} {
			if _, err := tasks.Ask(t.Context(), key, q); err != nil {
				t.Fatal(err)
			}
		}
		got, err := tasks.Ask(t.Context(), key, "六")
		if valid {
			if err != nil || !got.Usage.TokensKnown || got.Usage.ModelCalls != 2 || got.Usage.Tokens.TotalTokens != 28 {
				t.Fatal("摘要与主回答需要共用预算", err, got.Usage)
			}
		} else if !errors.Is(err, ErrInvalidSummary) || got.Usage.ModelCalls != 1 || got.Usage.Tokens.TotalTokens != 8 || model.Remaining() != 1 {
			t.Fatal("摘要未通过核验仍应计入消耗", err, got.Usage)
		}
	}
}

func TestModelSummarizer(t *testing.T) {
	_, req := fixture(t)
	f := HistoricalObservation{Turn: 1, Tool: "http_overview", EvidenceID: "E001", StartUTC: req.Scope.StartUTC, EndUTC: req.Scope.EndUTC, Summary: "5 次 5xx"}
	old := Summary{Through: 1, Facts: []HistoricalObservation{f}}
	next := []SummaryTurn{{Turn: 3, Question: "假设：连接池紧张", Answer: "待排查"}}
	good := `{"through":3,"facts":[{"turn":1,"tool":"http_overview","id":"E001"}],"hypotheses":[3]}`
	for _, tc := range []struct {
		name  string
		out   fake.ScriptedResult
		valid bool
	}{
		{"ok", done(good), true},
		{"unknown", done(strings.Replace(good, "E001", "E002", 1)), false},
		{"missing_arrays", done(`{"through":3}`), false},
		{"duplicate_id_field", done(strings.Replace(good, `"id"`, `"id":"E999","id"`, 1)), false},
		{"forged", done(strings.Replace(good, `"id"`, `"summary":"已确认故障","id"`, 1)), false},
		{"malformed", done("无法给出结构化回答"), false},
		{"tool_request", ask(call("c1", "http_overview")), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := fake.New(tc.out)
			s := ModelSummarizer{Model: provider, Name: "offline"}
			got, err := s.Summarize(t.Context(), old, next)
			if !tc.valid {
				if !errors.Is(err, ErrInvalidSummary) {
					t.Fatal(err)
				}
				return
			}
			if err != nil || got.Through != 3 || len(got.Facts) != 1 || got.Facts[0] != f || len(got.Hypotheses) != 1 || got.Hypotheses[0].Text != "连接池紧张" {
				t.Fatal(got, err)
			}
			r := provider.Requests()[0]
			if len(r.Tools) > 0 || len(r.Messages) != 2 || r.MaxOutputTokens <= 0 {
				t.Fatal(r)
			}
			var sent struct {
				Previous Summary
				Delta    []SummaryTurn
			}
			if json.Unmarshal([]byte(r.Messages[1].Content), &sent) != nil || sent.Previous.Through != 1 || len(sent.Delta) != 1 || sent.Delta[0].Turn != 3 {
				t.Fatal(sent)
			}
		})
	}
	p := fake.New(done(good))
	s := ModelSummarizer{Model: p, Name: "offline", Budget: TokenBudget{Window: 12}}
	if _, err := s.Summarize(t.Context(), old, next); !errors.Is(err, ErrContextBudget) || p.Remaining() != 1 {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Summarize(ctx, old, next); !errors.Is(err, context.Canceled) || p.Remaining() != 1 {
		t.Fatal(err)
	}
}
