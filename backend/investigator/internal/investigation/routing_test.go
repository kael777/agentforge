package investigation_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

func routed(scenario string) inv.Workflow {
	w := teamCase(scenario)
	w.Model, w.ModelName = nil, ""
	w.Routing = inv.LabRouting(false, false)
	return w
}

func TestRoutingTierSelection(t *testing.T) {
	for _, tc := range []struct {
		scene string
		goal  inv.Goal
		tiers string
		calls int
	}{
		{"backup", inv.Backup, "rules", 0}, {"gap", inv.Login, "rules", 0}, {"idle", inv.Login, "rules", 0},
		{"quiet", inv.Login, "rules fast", 1}, {"429", inv.Login, "rules fast fast", 2},
		{"pool", inv.Login, "rules fast reasoning fast", 3}, {"counter", inv.Login, "rules fast reasoning fast", 3},
		{"logs-down", inv.Login, "rules fast reasoning fast", 3},
	} {
		t.Run(tc.scene, func(t *testing.T) {
			r, err := routed(tc.scene).Run(t.Context(), shop, tc.goal, inv.Limits{})
			if err != nil || r.Chain == nil || r.Chain.TraceID == "" || r.Usage.ModelCalls != tc.calls {
				t.Fatal(err, r.Usage)
			}
			tiers := []string{}
			for _, h := range r.Chain.Hops {
				tiers = append(tiers, h.Tier)
			}
			if strings.Join(tiers, " ") != tc.tiers {
				t.Fatal(tiers)
			}
			ref, err := teamCase(tc.scene).Run(t.Context(), shop, tc.goal, inv.Limits{})
			a, _ := json.Marshal(r.Evidence)
			b, _ := json.Marshal(ref.Evidence)
			if err != nil || string(a) != string(b) || r.Conclusion.Verdict != ref.Conclusion.Verdict || r.Usage.ToolCalls != ref.Usage.ToolCalls {
				t.Fatal(err, r.Conclusion, ref.Conclusion)
			}
		})
	}
}

func TestRoutingProviderAndTrace(t *testing.T) {
	fast := fake.New(proposal(`{"check":"route_breakdown"}`), proposal(`{"check":"error_signals"}`))
	strong := fake.New(proposal(`{"check":"db_pool","delegate":"application"}`))
	w := routed("counter")
	w.Routing.Fast = inv.Endpoint{Name: "local-a", Provider: fast}
	w.Routing.Reasoning = inv.Endpoint{Name: "local-b", Provider: strong}
	r, err := w.Run(t.Context(), shop, inv.Login, inv.Limits{})
	if err != nil || r.Conclusion.Verdict != "weakened" {
		t.Fatal(err, r.Conclusion)
	}
	if len(fast.Requests()) != 2 || len(strong.Requests()) != 1 || len(r.Chain.Hops) != 4 {
		t.Fatal(r.Chain)
	}
	db, app := r.Chain.Hops[2], r.Chain.Hops[3]
	if db.ID == app.ID || db.Role != "database" || db.Depth != 1 || app.ParentID != db.ID || app.Role != "application" || app.Depth != 2 || app.Round != 3 || !app.Called || !db.Called {
		t.Fatal(db, app)
	}
	rawReport, _ := json.Marshal(r)
	var links struct {
		Rounds []struct {
			Delegations []struct {
				PlannedBy  string `json:"planned_by"`
				EvidenceID string `json:"evidence_id"`
			}
		}
	}
	if err := json.Unmarshal(rawReport, &links); err != nil {
		t.Fatal(err)
	}
	last := links.Rounds[2].Delegations
	if last[0].PlannedBy != app.ID || last[0].EvidenceID != "E004" || last[1].PlannedBy != db.ID || last[1].EvidenceID != "E005" || links.Rounds[0].Delegations[1].PlannedBy != r.Chain.Hops[0].ID {
		t.Fatal("missing or incorrect parent", links)
	}
	for _, p := range []struct {
		req  agent.CompletionRequest
		name string
	}{
		{fast.Requests()[0], "local-a"}, {fast.Requests()[1], "local-a"}, {strong.Requests()[0], "local-b"},
	} {
		req := p.req
		if req.Model != p.name || len(req.Messages) != 2 || len(req.Tools) != 0 || req.MaxOutputTokens != inv.ModelOutputTokens {
			t.Fatal(req)
		}
		body := req.Messages[1].Content
		for _, bad := range []string{"counter", "demo/shop", "api-01", "E001", "INJECT", "summary", "trace_id", "scope", "history"} {
			if strings.Contains(body, bad) {
				t.Fatal(body)
			}
		}
	}
}

func TestRoutingBlocksBeforeDispatch(t *testing.T) {
	for _, tc := range []struct {
		mode, want string
		calls      int
	}{
		{"mutual", "cycle", 3}, {"self", "cycle", 2}, {"depth", "depth_limit", 2}, {"budget", "model_limit", 2},
		{"unknown", "route_denied", 2}, {"wrong_step", "route_denied", 2}, {"duplicate", "invalid_response", 2},
		{"forged", "invalid_response", 2}, {"provider_error", "model_error", 2}, {"slow", "deadline", 2},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			w := routed("pool")
			w.Routing = inv.LabRouting(false, true)
			var answer string
			switch tc.mode {
			case "self":
				answer = `{"delegate":"database"}`
			case "depth":
				w.Routing.MaxDepth = 1
			case "budget":
				w.Routing.MaxCalls = 2
			case "unknown":
				answer = `{"delegate":"backup"}`
			case "wrong_step":
				answer = `{"check":"error_signals"}`
			case "duplicate":
				answer = `{"check":"db_pool","check":"db_pool"}`
			case "forged":
				answer = `{"check":"db_pool","role":"supervisor","depth":0}`
			case "provider_error":
				w.Routing.Reasoning.Provider = fake.New(fake.Fail(errors.New("PRIVATE")))
			case "slow":
				w.Routing.Reasoning.Provider = slowPlanner{}
			}
			if answer != "" {
				w.Routing.Reasoning.Provider = fake.New(proposal(answer))
			}
			src := &watched{Incident: source.DemoIncident("pool")}
			w.Source = src
			r, err := w.Run(t.Context(), shop, inv.Login, inv.Limits{ModelTimeout: 150 * time.Millisecond})
			if err == nil || r.StopReason != tc.want || r.Usage.ModelCalls != tc.calls || r.Usage.ToolCalls != 3 || src.calls.Load() != 0 || len(r.Evidence) != 3 || r.Conclusion.Verdict != "incomplete" || len(r.Rounds) != 2 {
				t.Fatalf("%v %+v %v", err, r.Usage, r.Chain)
			}
			if strings.Contains(err.Error(), "PRIVATE") {
				t.Fatal(err)
			}
			last := r.Chain.Hops[len(r.Chain.Hops)-1]
			if last.Outcome != tc.want {
				t.Fatal(last)
			}
			if slices.Contains([]string{"mutual", "self", "depth", "budget"}, tc.mode) && last.Called {
				t.Fatal("blocked hop dispatched", last)
			}
			if tc.mode == "mutual" && (last.Role != "database" || last.ParentID != r.Chain.Hops[3].ID || last.Depth != 3) {
				t.Fatal(r.Chain.Hops)
			}
		})
	}
}

func TestRoutingNewEvidenceAllowsFreshCall(t *testing.T) {
	w := routed("pool")
	w.Routing = inv.LabRouting(true, false)
	r, err := w.Run(t.Context(), shop, inv.Login, inv.Limits{})
	if err != nil || r.Conclusion.Verdict != "possible" || len(r.Rounds) != 4 || r.Usage.ModelCalls != 4 {
		t.Fatal(err, r.Chain, r.Usage)
	}
	h := r.Chain.Hops
	if h[2].Role != "database" || h[4].Role != "database" || h[2].Round == h[4].Round || h[4].Depth != 1 {
		t.Fatal(h)
	}
	w.Source = source.DemoIncident("logs-down")
	r, err = w.Run(t.Context(), shop, inv.Login, inv.Limits{})
	if err != nil || r.Usage.ToolCalls != 4 || r.Conclusion.Verdict != "inconclusive" {
		t.Fatal(err, r.Conclusion)
	}
}

func TestRoutingConcurrentRunsIsolated(t *testing.T) {
	var group sync.WaitGroup
	var seen sync.Map
	w := routed("pool")
	for _, app := range []string{"shop", "blog", "shop", "blog"} {
		group.Go(func() {
			r, err := w.Run(t.Context(), ops.Target{Environment: "demo", App: app}, inv.Login, inv.Limits{})
			if err != nil || r.Usage.ModelCalls != map[string]int{"shop": 3, "blog": 1}[app] {
				t.Errorf("%s %v %v", app, err, r.Usage)
				return
			}
			if _, ok := seen.LoadOrStore(r.Chain.TraceID, true); ok {
				t.Error("trace reused")
			}
		})
	}
	group.Wait()
}

func TestRoutingNoProgress(t *testing.T) {
	for _, tc := range []struct {
		answers      []fake.ScriptedResult
		want         string
		calls, tools int
	}{
		{[]fake.ScriptedResult{proposal(`{"check":"db_pool","delegate":"application"}`)}, "route_denied", 2, 3},
		{[]fake.ScriptedResult{proposal(`{"delegate":"application"}`), proposal(`{"delegate":"application"}`)}, "no_progress", 4, 4},
	} {
		w := routed("pool")
		w.Routing.Staged = true
		w.Routing.Reasoning.Provider = fake.New(tc.answers...)
		r, err := w.Run(t.Context(), shop, inv.Login, inv.Limits{})
		if err == nil || r.StopReason != tc.want || r.Usage.ModelCalls != tc.calls || r.Usage.ToolCalls != tc.tools {
			t.Error(err, r.Usage, r.Chain)
		}
	}
}

type changingAdvisor struct {
	source *changingInventory
}

func (a changingAdvisor) Complete(context.Context, agent.CompletionRequest) (agent.CompletionResponse, error) {
	a.source.changed.Store(true)
	return agent.CompletionResponse{FinishReason: agent.FinishReasonStop, Message: agent.Message{Role: agent.RoleAssistant, Content: `{"delegate":"application"}`}}, nil
}

func TestRoutingRecheckBeforeChild(t *testing.T) {
	w := routed("pool")
	src := &changingInventory{Incident: source.DemoIncident("pool")}
	w.Source = src
	w.Routing.Reasoning.Provider = changingAdvisor{source: src}
	r, err := w.Run(t.Context(), shop, inv.Login, inv.Limits{})
	if err == nil || r.StopReason != "scope_unavailable" || r.Usage.ModelCalls != 2 || r.Chain != nil || len(r.Evidence) != 0 || len(r.Rounds) != 0 {
		t.Fatal(r, err)
	}
}

func TestRoutingAccountsForBothModels(t *testing.T) {
	w := routed("pool")
	route := proposal(`{"check":"route_breakdown"}`)
	route.Response.UsageKnown = true
	route.Response.Usage = agent.TokenUsage{InputTokens: 6, OutputTokens: 2, TotalTokens: 8}
	logs := proposal(`{"check":"error_signals"}`)
	logs.Response.UsageKnown = true
	logs.Response.Usage = agent.TokenUsage{InputTokens: 8, OutputTokens: 2, TotalTokens: 10}
	db := proposal(`{"check":"db_pool","delegate":"application"}`)
	db.Response.UsageKnown = true
	db.Response.Usage = agent.TokenUsage{InputTokens: 9, OutputTokens: 4, TotalTokens: 13}
	w.Routing.Fast.Provider = fake.New(route, logs)
	w.Routing.Reasoning.Provider = fake.New(db)
	r, err := w.Run(t.Context(), shop, inv.Login, inv.Limits{})
	if err != nil || !r.Usage.TokensKnown || r.Usage.Tokens.TotalTokens != 31 || r.Usage.ModelCalls != 3 {
		t.Fatal(err, r.Usage)
	}
}
