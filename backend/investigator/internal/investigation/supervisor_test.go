package investigation_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/adkrun"
	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

func teamCase(scenario string) inv.Workflow {
	w := classroom(scenario)
	w.Specialists = adkrun.Specialists{}
	return w
}

func TestSupervisorMatchesSingleAgent(t *testing.T) {
	for _, scene := range []string{"pool", "counter", "logs-down", "quiet", "gap", "idle", "429", "backup"} {
		t.Run(scene, func(t *testing.T) {
			goal := inv.Login
			if scene == "backup" {
				goal = inv.Backup
			}
			single, err := classroom(scene).Run(t.Context(), shop, goal, inv.Limits{})
			if err != nil {
				t.Fatal(err)
			}
			team, err := teamCase(scene).Run(t.Context(), shop, goal, inv.Limits{})
			if err != nil {
				t.Fatal(err, team.Rounds)
			}
			roles := map[string]string{"scrape_status": "monitor", "http_overview": "gateway", "route_breakdown": "gateway", "error_signals": "application", "db_pool": "database", "backup_freshness": "backup"}
			ids := map[string]bool{}
			for i, r := range team.Rounds {
				if len(r.Delegations) != len(r.Facts) {
					t.Fatalf("missing handoff %+v", r)
				}
				for j, d := range r.Delegations {
					f := r.Facts[j]
					if d.ID == "" || ids[d.ID] || d.Role != roles[f.Tool] || d.Signal != f.Signal || d.EvidenceID != f.ID || d.Failure != "" {
						t.Fatalf("bad receipt %+v for %+v", d, f)
					}
					ids[d.ID] = true
				}
				team.Rounds[i].Delegations = nil
			}
			a, _ := json.Marshal(single)
			b, _ := json.Marshal(team)
			if string(a) != string(b) {
				t.Fatalf("supervision changed evidence or decision: %+v / %+v", single.Conclusion, team.Conclusion)
			}
		})
	}
}

type specialistFunc func(context.Context, inv.Assignment, inv.ReadProbe) (inv.Finding, error)

func (f specialistFunc) Investigate(ctx context.Context, a inv.Assignment, read inv.ReadProbe) (inv.Finding, error) {
	return f(ctx, a, read)
}

func TestSupervisorLimitsWorkerContext(t *testing.T) {
	for _, scene := range []string{"pool", "429", "gap"} {
		w := teamCase(scene)
		w.Specialists = specialistFunc(func(ctx context.Context, a inv.Assignment, read inv.ReadProbe) (inv.Finding, error) {
			// 网关第二次出场时，只需要它自己上次看到的趋势。其他专家没有对话历史。
			want := ""
			if a.Objective == "login" {
				want = "traffic"
				if scene == "429" {
					want = "rate"
				}
			}
			if a.Prior != want {
				t.Errorf("wrong private history %+v", a)
			}
			return (adkrun.Specialists{}).Investigate(ctx, a, func(tool, filter string) (json.RawMessage, error) {
				data, err := read(tool, filter)
				raw, _ := json.Marshal(a)
				for _, bad := range []string{"demo/shop", "api-03", "gw-a", "INJECT", "scope", "instance_ids", "E001", "messages"} {
					if strings.Contains(string(raw), bad) || strings.Contains(string(data), bad) {
						t.Errorf("%s context leaked %s: %s / %s", a.Role, bad, raw, data)
					}
				}
				return data, err
			})
		})
		if _, err := w.Run(t.Context(), shop, inv.Login, inv.Limits{}); err != nil {
			t.Fatal(scene, err)
		}
	}
}

type watched struct {
	source.Incident
	calls atomic.Int32
}

func (r *watched) Pool(ctx context.Context, s ops.Scope) (ops.Pool, error) {
	r.calls.Add(1)
	return r.Incident.Pool(ctx, s)
}
func TestSupervisorRefusesBadWorker(t *testing.T) {
	for _, tc := range []struct {
		mode  string
		reads int32
	}{
		{"wrong_role", 0}, {"wrong_filter", 0}, {"silent", 0}, {"fake", 1}, {"repeat", 1}, {"wrong_id", 1}, {"error", 0},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			w := teamCase("counter")
			src := &watched{Incident: source.DemoIncident("counter")}
			w.Source = src
			w.Specialists = specialistFunc(func(ctx context.Context, a inv.Assignment, read inv.ReadProbe) (inv.Finding, error) {
				if a.Role != "database" {
					return (adkrun.Specialists{}).Investigate(ctx, a, read)
				}
				f := inv.Finding{TaskID: a.ID, Signal: "not_rising"}
				switch tc.mode {
				case "wrong_role":
					_, _ = read("error_signals", "timeout")
				case "wrong_filter":
					_, _ = read("db_pool", "demo/blog")
				case "silent":
				case "error":
					return f, errors.New("PRIVATE")
				default:
					_, _ = read("db_pool", "")
					switch tc.mode {
					case "repeat":
						_, _ = read("db_pool", "")
					case "fake":
						f.Signal = "rising"
					case "wrong_id":
						f.TaskID = "stale"
					}
				}
				return f, nil
			})
			r, err := w.Run(t.Context(), shop, inv.Login, inv.Limits{})
			if err == nil || r.StopReason != "delegation_error" || r.Conclusion.Verdict != "incomplete" || len(r.Evidence) != 4 || src.calls.Load() != tc.reads || r.Usage.ToolCalls != 5 {
				t.Fatalf("%v %s %+v %d", err, r.StopReason, r.Conclusion, src.calls.Load())
			}
			d := r.Rounds[2].Delegations[1]
			if d.EvidenceID != "" || d.Signal != "" || d.Failure != "delegation_error" || strings.Contains(err.Error(), "PRIVATE") {
				t.Fatal(d, err)
			}
		})
	}
}

func TestSupervisorNoReplayOrRetainedCapability(t *testing.T) {
	w := teamCase("backup")
	var old inv.Finding
	var stale inv.ReadProbe
	w.Specialists = specialistFunc(func(ctx context.Context, a inv.Assignment, read inv.ReadProbe) (inv.Finding, error) {
		got, err := (adkrun.Specialists{}).Investigate(ctx, a, read)
		if stale == nil {
			old, stale = got, read
		}
		return old, err
	})
	r, err := w.Run(t.Context(), shop, inv.Backup, inv.Limits{})
	if err != nil || r.Conclusion.Verdict != "stale" {
		t.Fatal(r, err)
	}
	if data, err := stale("backup_freshness", ""); err == nil || len(data) > 0 {
		t.Fatal("retained grant accepted")
	}
	r, err = w.Run(t.Context(), shop, inv.Backup, inv.Limits{})
	if err == nil || r.StopReason != "delegation_error" || len(r.Evidence) != 0 {
		t.Fatal(err, r)
	}
}

func TestSupervisorSharedBudgetAndFailure(t *testing.T) {
	w := teamCase("pool")
	r, err := w.Run(t.Context(), shop, inv.Login, inv.Limits{MaxTurns: 4})
	if err == nil || r.StopReason != "limit" || len(r.Evidence) != 3 || r.Usage.ToolCalls != 3 {
		t.Fatal(r, err)
	}
	w.Source = brokenPool{source.DemoIncident("pool"), "slow"}
	r, err = w.Run(t.Context(), shop, inv.Login, inv.Limits{ToolTimeout: 250 * time.Millisecond})
	if !errors.Is(err, context.DeadlineExceeded) || len(r.Evidence) != 4 || r.Conclusion.Verdict != "incomplete" {
		t.Fatal(err, r.Conclusion)
	}
	w.Source = blockingReads{source.DemoIncident("pool"), make(chan struct{})}
	r, err = w.Run(t.Context(), shop, inv.Login, inv.Limits{ToolTimeout: 2 * time.Second})
	if err != nil || r.Evidence[0].Tool != "scrape_status" {
		t.Fatal(err, r.Conclusion)
	}
}

func TestSupervisorConcurrentInvestigations(t *testing.T) {
	w := teamCase("pool")
	var wg sync.WaitGroup
	seen := sync.Map{}
	for _, app := range []string{"shop", "blog", "shop", "blog"} {
		wg.Go(func() {
			r, err := w.Run(t.Context(), ops.Target{Environment: "demo", App: app}, inv.Login, inv.Limits{})
			if err != nil || r.Conclusion.Verdict != map[string]string{"shop": "possible", "blog": "no_signal"}[app] || !slices.Contains(r.Conclusion.Refs, "E001") {
				t.Errorf("%s %v %+v", app, err, r.Conclusion)
			}
			for _, round := range r.Rounds {
				for _, d := range round.Delegations {
					if _, loaded := seen.LoadOrStore(d.ID, true); loaded {
						t.Error("shared assignment", d)
					}
				}
			}
		})
	}
	wg.Wait()
}

func TestSupervisorConcurrentReadOnce(t *testing.T) {
	w := teamCase("pool")
	src := &watched{Incident: source.DemoIncident("pool")}
	w.Source = src
	w.Specialists = specialistFunc(func(ctx context.Context, a inv.Assignment, read inv.ReadProbe) (inv.Finding, error) {
		if a.Role != "database" {
			return (adkrun.Specialists{}).Investigate(ctx, a, read)
		}
		var group sync.WaitGroup
		for range 2 {
			group.Go(func() { _, _ = read("db_pool", "") })
		}
		group.Wait()
		return inv.Finding{TaskID: a.ID, Signal: "rising"}, nil
	})
	r, err := w.Run(t.Context(), shop, inv.Login, inv.Limits{})
	if err == nil || r.StopReason != "delegation_error" || src.calls.Load() != 1 || len(r.Evidence) != 4 {
		t.Fatal(err, src.calls.Load(), r.Conclusion)
	}
}

type changingInventory struct {
	source.Incident
	changed atomic.Bool
}

func (c *changingInventory) Bind(ctx context.Context, t ops.Target, d time.Duration) (ops.Scope, error) {
	s, err := c.Incident.Bind(ctx, t, d)
	if c.changed.Load() {
		s.Revision++
	}
	return s, err
}

func TestSupervisorWithdrawsReceiptsOnInventoryChange(t *testing.T) {
	w := teamCase("pool")
	src := &changingInventory{Incident: source.DemoIncident("pool")}
	w.Source = src
	w.Specialists = specialistFunc(func(ctx context.Context, a inv.Assignment, read inv.ReadProbe) (inv.Finding, error) {
		f, err := (adkrun.Specialists{}).Investigate(ctx, a, read)
		if a.Objective == "login" {
			src.changed.Store(true)
		}
		return f, err
	})
	r, err := w.Run(t.Context(), shop, inv.Login, inv.Limits{})
	if err == nil || r.StopReason != "scope_unavailable" || r.Usage.ToolCalls != 3 || len(r.Rounds) != 0 || len(r.Evidence) != 0 || r.Scope.Target != "" || len(r.Conclusion.Refs) != 0 {
		t.Fatal(r, err)
	}
}

func TestSupervisorStagedSkipsDatabaseOnMissingLogs(t *testing.T) {
	w := teamCase("logs-down")
	w.Model = inv.OfflinePlanner{Staged: true}
	w.Parallelism = 1
	src := &watched{Incident: source.DemoIncident("logs-down")}
	w.Source = src
	r, err := w.Run(t.Context(), shop, inv.Login, inv.Limits{})
	if err != nil || r.Conclusion.Verdict != "inconclusive" || src.calls.Load() != 0 || r.Usage.ToolCalls != 4 || !slices.Equal(r.Conclusion.Gaps, []string{"E004"}) {
		t.Fatal(r, err)
	}
}
