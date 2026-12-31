package investigation_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

var shop = ops.Target{Environment: "demo", App: "shop"}

func classroom(scenario string) inv.Workflow {
	return inv.Workflow{Source: source.DemoIncident(scenario), Model: inv.OfflinePlanner{}, ModelName: "offline", Parallelism: 2}
}

func TestWorkflowEvidenceChangesPlan(t *testing.T) {
	for _, tc := range []struct {
		scene           string
		goal            inv.Goal
		verdict, probes string
		rounds          int
	}{
		{"pool", inv.Login, "possible", "scrape_status http_overview route_breakdown error_signals db_pool", 3},
		{"counter", inv.Login, "weakened", "scrape_status http_overview route_breakdown error_signals db_pool", 3},
		{"logs-down", inv.Login, "inconclusive", "scrape_status http_overview route_breakdown error_signals db_pool", 3},
		{"429", inv.Login, "observed_429", "scrape_status http_overview route_breakdown error_signals", 3},
		{"gap", inv.Login, "insufficient", "scrape_status http_overview", 1},
		{"idle", inv.Login, "no_traffic", "scrape_status http_overview", 1},
		{"quiet", inv.Login, "no_signal", "scrape_status http_overview route_breakdown", 2},
		{"backup", inv.Backup, "stale", "backup_freshness", 1},
		{"pool", inv.Backup, "fresh", "backup_freshness", 1},
	} {
		t.Run(tc.scene+"-"+string(tc.goal), func(t *testing.T) {
			r, err := classroom(tc.scene).Run(t.Context(), shop, tc.goal, inv.Limits{})
			if err != nil || r.StopReason != "stop" || r.Conclusion.Verdict != tc.verdict || r.Conclusion.Decision != "stop" || r.Conclusion.Next == "" {
				t.Fatalf("%+v %v", r.Conclusion, err)
			}
			names := strings.Fields(tc.probes)
			if len(r.Rounds) != tc.rounds || r.Usage.ModelCalls != tc.rounds || r.Usage.ToolCalls != len(names) || len(r.Evidence) != len(names) {
				t.Fatalf("%+v", r.Usage)
			}
			var ids []string
			for i, round := range r.Rounds {
				if len(round.Plan.Steps) != len(round.Facts) || (i < tc.rounds-1 && round.Review.Decision != "replan") {
					t.Fatalf("%+v", round)
				}
				for j, f := range round.Facts {
					k := len(ids)
					e := r.Evidence[k]
					if f.ID != fmt.Sprintf("E%03d", k+1) || f.ID != e.ID || f.Tool != e.Tool || e.Tool != names[k] || f.Tool != round.Plan.Steps[j] || f.Summary == "" {
						t.Fatalf("%+v", f)
					}
					ids = append(ids, f.ID)
				}
				if !slices.Equal(ids, round.Review.Refs) {
					t.Fatal(round.Review)
				}
			}
			if !slices.Equal(ids, r.Conclusion.Refs) {
				t.Fatal(r.Conclusion)
			}
			raw, _ := json.Marshal(r)
			if strings.Contains(string(raw), "INJECT") {
				t.Fatal("raw logs in report")
			}
		})
	}
}

func proposal(text string) fake.ScriptedResult {
	return fake.Reply(agent.CompletionResponse{Message: agent.Message{Role: agent.RoleAssistant, Content: text}, FinishReason: agent.FinishReasonStop})
}

func TestWorkflowRejectWholePlan(t *testing.T) {
	for _, bad := range []string{
		`{"hypothesis":"baseline","steps":["scrape_status","restart"]}`,
		`{"hypothesis":"baseline","steps":["http_overview","backup_freshness"]}`,
		`{"hypothesis":"baseline","steps":["http_overview","http_overview"]}`,
		`{"hypothesis":"pool","steps":["db_pool"]}`,
		`{"hypothesis":"route","steps":["route_breakdown"]}`,
		`{"hypothesis":"baseline","steps":["scrape_status"],"target":"demo/blog"}`,
		`{"hypothesis":"baseline","steps":["scrape_status"],"refs":["E099"]}`,
		`{"hypothesis":"baseline","steps":[],"steps":["scrape_status"]}`,
		`{"hypothesis":"baseline","steps":[]}`,
		`{"hypothesis":"confirmed","steps":["http_overview"]}`,
	} {
		w := classroom("pool")
		w.Model = fake.New(proposal(bad))
		r, err := w.Run(t.Context(), shop, inv.Login, inv.Limits{})
		if err == nil || r.StopReason != "invalid_response" || r.Usage.ToolCalls != 0 || len(r.Evidence) != 0 || r.Usage.ModelCalls != 1 {
			t.Errorf("accepted %s %+v", bad, r)
		}
	}
}

func TestWorkflowPlannerSeesOnlyFacts(t *testing.T) {
	one := proposal(`{"hypothesis":"baseline","steps":["http_overview"]}`)
	p := fake.New(one, proposal(`{"hypothesis":"baseline","steps":["scrape_status"]}`), one)
	w := classroom("counter")
	w.Model = p
	r, err := w.Run(t.Context(), shop, inv.Login, inv.Limits{})
	if err == nil || r.StopReason != "invalid_response" || r.Usage.ToolCalls != 2 || len(r.Evidence) != 2 || r.Evidence[0].Tool != "http_overview" {
		t.Fatal(r, err)
	}
	req := p.Requests()[2]
	if len(req.Tools) != 0 || len(req.Messages) != 2 || req.MaxOutputTokens != inv.ModelOutputTokens {
		t.Fatal(req)
	}
	body := req.Messages[1].Content
	for _, bad := range []string{"counter", "demo/shop", "api-01", "gw-a", "instance_ids", "INJECT"} {
		if strings.Contains(body, bad) {
			t.Fatal(body)
		}
	}
	for _, need := range []string{"E001", "E002", "replan"} {
		if !strings.Contains(body, need) {
			t.Fatal(body)
		}
	}
}

type blockingReads struct {
	source.Incident
	overviewDone chan struct{}
}

func (s blockingReads) Scrape(ctx context.Context, b ops.Scope) (ops.Coverage, error) {
	select {
	case <-s.overviewDone:
		return s.Incident.Scrape(ctx, b)
	case <-ctx.Done():
		return ops.Coverage{}, ctx.Err()
	}
}
func (s blockingReads) Overview(ctx context.Context, b ops.Scope) (ops.Overview, error) {
	defer close(s.overviewDone)
	return s.Incident.Overview(ctx, b)
}
func TestWorkflowParallelBarrier(t *testing.T) {
	w := classroom("pool")
	w.Source = blockingReads{source.DemoIncident("pool"), make(chan struct{})}
	r, err := w.Run(t.Context(), shop, inv.Login, inv.Limits{ToolTimeout: 2 * time.Second})
	if err != nil || r.Evidence[0].Tool != "scrape_status" || r.Evidence[0].ID != "E001" {
		t.Fatal(err, r)
	}
	w = classroom("pool")
	w.Parallelism = 1
	serial, err := w.Run(t.Context(), shop, inv.Login, inv.Limits{})
	a, _ := json.Marshal(r)
	b, _ := json.Marshal(serial)
	if err != nil || string(a) != string(b) {
		t.Fatalf("serial and parallel differ: %v", err)
	}
}

type brokenPool struct {
	source.Incident
	mode string
}

func (s brokenPool) Pool(ctx context.Context, b ops.Scope) (ops.Pool, error) {
	p, err := s.Incident.Pool(ctx, b)
	switch s.mode {
	case "scope":
		p.Scope.Target = "demo/blog"
	case "negative":
		p.Waits = -1
	case "failed":
		return ops.Pool{}, errors.New("PRIVATE")
	case "slow":
		<-ctx.Done()
		return ops.Pool{}, ctx.Err()
	}
	return p, err
}
func TestWorkflowPartialFailure(t *testing.T) {
	for _, mode := range []string{"scope", "negative", "failed", "slow"} {
		w := classroom("pool")
		w.Source = brokenPool{source.DemoIncident("pool"), mode}
		l := inv.Limits{}
		want := "tool_error"
		if mode == "slow" {
			l.ToolTimeout = 100 * time.Millisecond
			want = "deadline"
		}
		r, err := w.Run(t.Context(), shop, inv.Login, l)
		if err == nil || r.StopReason != want || len(r.Evidence) != 4 || r.Conclusion.Verdict != "incomplete" || len(r.Conclusion.Refs) != 4 || strings.Contains(err.Error(), "PRIVATE") {
			t.Fatalf("%s %v %s %d %+v", mode, err, r.StopReason, len(r.Evidence), r.Conclusion)
		}
	}
}

type revoked struct {
	source.Incident
	binds int
}

func (s *revoked) Bind(ctx context.Context, t ops.Target, d time.Duration) (ops.Scope, error) {
	s.binds++
	if s.binds > 1 {
		return ops.Scope{}, errors.New("PRIVATE")
	}
	return s.Incident.Bind(ctx, t, d)
}
func TestWorkflowAuthorizationAndLimits(t *testing.T) {
	w := classroom("pool")
	r, err := w.Run(t.Context(), shop, inv.Login, inv.Limits{MaxTurns: 4})
	if err == nil || r.StopReason != "limit" || r.Usage.ToolCalls != 3 || r.Usage.ModelCalls != 2 || len(r.Evidence) != 3 || r.Conclusion.Verdict != "incomplete" {
		t.Fatal(r, err)
	}
	w.Model = fake.New(proposal(`{"hypothesis":"baseline","steps":["http_overview","scrape_status"]}`))
	r, err = w.Run(t.Context(), shop, inv.Login, inv.Limits{MaxTurns: 2})
	if err == nil || r.StopReason != "limit" || r.Usage.ToolCalls != 0 {
		t.Fatal(r, err)
	}
	w = classroom("pool")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r, err = w.Run(ctx, shop, inv.Login, inv.Limits{})
	if !errors.Is(err, context.Canceled) || r.Usage.ModelCalls != 0 {
		t.Fatal(r, err)
	}
	w.Source = &revoked{Incident: source.DemoIncident("pool")}
	r, err = w.Run(t.Context(), shop, inv.Login, inv.Limits{})
	if err == nil || len(r.Evidence) != 0 || len(r.Rounds) != 0 || r.Usage.ModelCalls != 1 || len(r.Conclusion.Refs) != 0 {
		t.Fatal(r, err)
	}
}
