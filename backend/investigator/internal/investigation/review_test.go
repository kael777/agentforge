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

func TestWorkflowReflectionCitesRelevantFacts(t *testing.T) {
	for _, tc := range []struct {
		scene                  string
		support, against, gaps []string
	}{
		{"pool", []string{"E004", "E005"}, nil, nil},
		{"counter", []string{"E004"}, []string{"E005"}, nil},
		{"logs-down", []string{"E005"}, nil, []string{"E004"}},
		{"gap", nil, nil, []string{"E001"}},
		{"429", []string{"E003", "E004"}, nil, nil},
	} {
		r, err := classroom(tc.scene).Run(t.Context(), shop, inv.Login, inv.Limits{})
		a := r.Conclusion
		if err != nil || !slices.Equal(a.Supports, tc.support) || !slices.Equal(a.Against, tc.against) || !slices.Equal(a.Gaps, tc.gaps) {
			t.Fatalf("%s: %+v %v", tc.scene, a, err)
		}
	}
}

type altered struct {
	source.Incident
	mode string
}

func (a altered) Login(ctx context.Context, s ops.Scope, class string) (ops.LoginRoute, error) {
	v, err := a.Incident.Login(ctx, s, class)
	switch a.mode {
	case "impossible":
		v.Errors = 6
	case "too_many":
		v.Requests = 201
	case "empty":
		v.Requests, v.Errors, v.P95MS = 0, 0, 0
	case "class":
		v.Class = "429"
	}
	return v, err
}
func (a altered) Overview(ctx context.Context, s ops.Scope) (ops.Overview, error) {
	v, err := a.Incident.Overview(ctx, s)
	switch a.mode {
	case "missing":
		v.Trend = nil
	case "mixed":
		v.Trend.RateLimited = 4
	case "bad_count":
		v.Trend.RateLimited = 196
	case "bad_scope":
		v.Scope.Revision++
	}
	return v, err
}
func TestRouteDenominator(t *testing.T) {
	for _, tc := range []struct {
		mode, verdict string
		count         int
	}{
		{"impossible", "incomplete", 2}, {"too_many", "incomplete", 2}, {"class", "incomplete", 2}, {"empty", "no_traffic", 3},
		{"missing", "insufficient", 2}, {"mixed", "inconclusive", 2}, {"bad_count", "incomplete", 1}, {"bad_scope", "incomplete", 1},
	} {
		w := classroom("pool")
		w.Source = altered{source.DemoIncident("pool"), tc.mode}
		r, err := w.Run(t.Context(), shop, inv.Login, inv.Limits{})
		if (err != nil) != (tc.verdict == "incomplete") || len(r.Evidence) != tc.count || r.Conclusion.Verdict != tc.verdict {
			t.Fatalf("%s %v %+v", tc.mode, err, r.Conclusion)
		}
	}
}

type slowPlanner struct{}

func (slowPlanner) Complete(ctx context.Context, _ agent.CompletionRequest) (agent.CompletionResponse, error) {
	<-ctx.Done()
	return agent.CompletionResponse{}, ctx.Err()
}
func TestWorkflowModelFailures(t *testing.T) {
	for _, tc := range []struct {
		model  agent.LLMProvider
		reason string
	}{
		{slowPlanner{}, "deadline"},
		{fake.New(fake.Fail(errors.New("PRIVATE"))), "model_error"},
		{fake.New(proposal(strings.Repeat("x", 2049))), "limit"},
		{fake.New(fake.Reply(agent.CompletionResponse{Message: agent.Message{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{{Name: "db_pool"}}}, FinishReason: agent.FinishReasonToolCalls})), "invalid_response"},
	} {
		w := classroom("pool")
		w.Model = tc.model
		r, err := w.Run(t.Context(), shop, inv.Login, inv.Limits{ModelTimeout: 100 * time.Millisecond})
		if err == nil || strings.Contains(err.Error(), "PRIVATE") || r.StopReason != tc.reason || r.Usage.ModelCalls != 1 || r.Usage.ToolCalls != 0 {
			t.Fatal(err, r)
		}
	}
}

func TestWorkflowConcurrentScopes(t *testing.T) {
	w := classroom("pool")
	var wg sync.WaitGroup
	for _, app := range []string{"shop", "blog"} {
		wg.Go(func() {
			goal := ops.Target{Environment: "demo", App: app}
			r, err := w.Run(t.Context(), goal, inv.Login, inv.Limits{})
			want := map[string]string{"blog": "no_signal", "shop": "possible"}[app]
			if err != nil || r.Conclusion.Verdict != want || r.Evidence[0].ID != "E001" {
				t.Errorf("%s %v %+v", app, err, r.Conclusion)
				return
			}
			for _, e := range r.Evidence {
				var v struct{ Scope ops.Scope }
				if json.Unmarshal(e.Data, &v) != nil || v.Scope.Target != "demo/"+app {
					t.Errorf("%s mixed scope %+v", app, v)
				}
			}
		})
	}
	wg.Wait()
}
