package investigation_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
	"github.com/kael777/agentforge/backend/investigator/internal/telemetry"
)

func TestTraceReflectsActualDelegationAndParallelChecks(t *testing.T) {
	ctx, rec := telemetry.Begin(t.Context())
	r, err := routed("counter").Run(ctx, shop, inv.Login, inv.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	v := rec.Finish(r.StopReason)
	if v.TraceID != r.Chain.TraceID || v.Totals.Attempts != 3 || v.Totals.MissingUsage != 3 || len(v.Spans) != 19 {
		t.Fatal(v)
	}
	raw, _ := json.Marshal(v)
	for _, secret := range []string{"demo/shop", "api-01", "INJECT", "status_class", "login_failed", "回答", "timeout_count"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal(secret, string(raw))
		}
	}
	byID := map[string]telemetry.Span{}
	plans := map[string]telemetry.Span{}
	for _, s := range v.Spans {
		if s.ID == "" || byID[s.ID].ID != "" || s.StartNS < 0 || s.DurationNS < 0 {
			t.Fatal(s)
		}
		byID[s.ID] = s
		if s.Op == "plan" {
			plans[s.Hop] = s
		}
	}
	if len(plans) != 4 || plans["C004"].ParentID != plans["C003"].ID || plans["C004"].Name != "application" || plans["C003"].Name != "database" {
		t.Fatal(plans)
	}
	workers, tools := 0, 0
	for _, s := range v.Spans {
		parent := byID[s.ParentID]
		switch s.Op {
		case "specialist":
			workers++
			if parent.Op != "supervisor" || byID[s.LinkedPlan].Op != "plan" || s.LinkedPlan != plans[s.Hop].ID {
				t.Fatal(s)
			}
		case "tool":
			tools++
			if parent.Op != "specialist" || s.Name == "db_pool" && parent.Name != "database" || s.Name == "error_signals" && parent.Hop != "C004" {
				t.Fatal(parent, s)
			}
		case "model":
			if parent.Op != "plan" {
				t.Fatal(s)
			}
		}
	}
	if workers != 5 || tools != 5 {
		t.Fatal(workers, tools)
	}
}

func TestBlockedDelegationDoesNotBill(t *testing.T) {
	w := routed("counter")
	w.Routing = inv.LabRouting(false, true)
	ctx, rec := telemetry.Begin(t.Context())
	r, err := w.Run(ctx, shop, inv.Login, inv.Limits{})
	v := rec.Finish(r.StopReason)
	if err == nil || v.Totals.Attempts != 3 || v.Spans[0].Outcome != "cycle" {
		t.Fatal(err, v)
	}
	for _, s := range v.Spans {
		if s.Op == "plan" && s.Hop == "C005" && s.Outcome == "cycle" {
			return
		}
	}
	t.Fatal(v)
}

func TestLoopRetryIsASeparateSpan(t *testing.T) {
	ctx, rec := telemetry.Begin(t.Context())
	src := source.DemoIncident("counter")
	scope, err := src.Bind(ctx, shop, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	reply := func(n int) agent.CompletionResponse {
		return agent.CompletionResponse{UsageKnown: true, Usage: agent.TokenUsage{InputTokens: n, TotalTokens: n}, Message: agent.Message{Role: agent.RoleAssistant, Content: "PRIVATE"}, FinishReason: agent.FinishReasonStop}
	}
	provider := fake.New(fake.ScriptedResult{Response: reply(50), Err: context.DeadlineExceeded}, fake.Reply(reply(30)))
	runner := inv.Runner{Reader: src, Model: provider, ModelName: "lab-fast"}
	r, err := runner.Run(ctx, inv.Request{Question: "PRIVATE", Scope: scope, Limits: inv.Limits{MaxModelRetries: 1}})
	v := rec.Finish(r.StopReason)
	if err != nil || v.Totals.Attempts != 2 || v.Totals.Retries != 1 || v.Totals.Failures != 1 || v.Totals.Tokens != 80 || v.Totals.MicroUSD != 80 {
		t.Fatal(v, err)
	}
}
