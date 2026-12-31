package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/chat"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
	"github.com/kael777/agentforge/backend/investigator/internal/evals"
	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/report"
)

func pair() config {
	return config{vendors: []chat.Vendor{chat.DeepSeek, chat.OpenAI}, selected: "counter", repeat: 2, live: true, limit: 12}
}

type candidate struct {
	vendor chat.Vendor
	order  *[]chat.Vendor
	forge  bool
}

func (c candidate) Complete(ctx context.Context, req agent.CompletionRequest) (agent.CompletionResponse, error) {
	if !strings.HasPrefix(req.Messages[1].Content, "[") {
		return (inv.OfflinePlanner{Staged: c.vendor == chat.OpenAI}).Complete(ctx, req)
	}
	*c.order = append(*c.order, c.vendor)
	resp, err := (report.OfflineWriter{}).Complete(ctx, req)
	if c.forge && c.vendor == chat.OpenAI {
		resp.Message.Content = `{"claims":[{"kind":"confirmed","fact_key":"db_timeout","evidence_ids":["E999"]}],"next_check":"trace"}`
	}
	return resp, err
}

// 注入两种真实可分辨的策略，分别一次取两条证据、分两次取证。
func TestPairedOutcomes(t *testing.T) {
	data, _ := evals.Load()
	for _, forge := range []bool{false, true} {
		var order []chat.Vendor
		open := func(v chat.Vendor, live bool) (agent.LLMProvider, func(), error) {
			if !live {
				t.Fatal("wrong mode")
			}
			return candidate{v, &order, forge}, func() {}, nil
		}
		e, err := runExperiment(t.Context(), data, pair(), open)
		if err != nil || !e.Complete || e.Mode != "live" || !slices.Equal(order, []chat.Vendor{chat.DeepSeek, chat.OpenAI, chat.OpenAI, chat.DeepSeek}) {
			t.Fatal(err, order)
		}
		a, b := e.Sides[0], e.Sides[1]
		if a.Calls != 8 || b.Calls != 10 || a.Tools != 10 || b.Tools != 10 || a.Tasks.Hit != 2 {
			t.Fatal(a.Calls, b.Calls, a.Tools, b.Tools, a.Tasks)
		}
		if forge {
			if b.Tasks.Hit != 0 || !slices.Equal(e.Differences, []string{"counter#1", "counter#2"}) || len(b.Trials[0].Statements) > 0 || b.Trials[0].Verdict != "weakened" {
				t.Fatal(e.Differences, b.Tasks, b.Trials[0])
			}
		} else if b.Tasks.Hit != 2 || len(e.Differences) != 0 {
			t.Fatal(e.Differences, b.Tasks)
		}
	}
}

func TestLivePreflightAndStop(t *testing.T) {
	data, _ := evals.Load()
	for _, failure := range []error{chat.ErrMissingKey, chat.ErrRateLimited, context.DeadlineExceeded, errors.New("PRIVATE")} {
		p := fake.New(fake.Fail(failure))
		closed := 0
		open := func(v chat.Vendor, live bool) (agent.LLMProvider, func(), error) {
			if v == chat.OpenAI && failure == chat.ErrMissingKey {
				return nil, nil, chat.ErrMissingKey
			}
			return p, func() { closed++ }, nil
		}
		e, err := runExperiment(t.Context(), data, pair(), open)
		if failure == chat.ErrMissingKey {
			if !errors.Is(err, chat.ErrMissingKey) || len(p.Requests()) != 0 || closed != 1 {
				t.Fatal(err, closed)
			}
			continue
		}
		if err != nil || closed != 2 || e.Complete || len(p.Requests()) != 1 || e.Sides[0].Missing != 1 || len(e.Sides[1].Trials) > 0 || len(e.Differences) != 0 {
			t.Fatal(err, closed, len(p.Requests()))
		}
		raw, _ := json.Marshal(e)
		if strings.Contains(string(raw), "PRIVATE") {
			t.Fatal("raw provider error exposed")
		}
		reason := "provider_error"
		if failure == chat.ErrRateLimited {
			reason = "rate_limited"
		}
		if failure == context.DeadlineExceeded {
			reason = "deadline"
		}
		if e.Interruption != reason {
			t.Fatal(e.Interruption)
		}
	}
}
