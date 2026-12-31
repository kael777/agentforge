package main

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/evals"
	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
)

func goDrivers(t *testing.T) map[string]inv.Driver {
	t.Helper()
	graph, err := newEino(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return map[string]inv.Driver{"eino": graph, "adk": runADK}
}

// 先独立测试控制流，不能只靠对比最终报告验证框架实际跑了哪些节点。
func testRoute(t *testing.T, d inv.Driver) {
	t.Helper()
	for _, rounds := range []int{1, 3, 2} {
		n := 0
		err := d(t.Context(), func(s inv.Step) (inv.Transition, error) {
			round := n/3 + 1
			node := []string{"plan", "tools", "review"}[n%3]
			n++
			if s.Node != node || s.Round != round {
				return inv.Transition{}, errors.New("bad state")
			}
			switch node {
			case "plan":
				return inv.Transition{Tools: []string{"scrape_status", "http_overview"}}, nil
			case "tools":
				if !slices.Equal(s.Tools, []string{"scrape_status", "http_overview"}) {
					return inv.Transition{}, errors.New("tool list lost")
				}
			case "review":
				if round == rounds {
					return inv.Transition{Decision: "stop"}, nil
				}
				return inv.Transition{Decision: "replan"}, nil
			}
			return inv.Transition{}, nil
		})
		if err != nil || n != rounds*3 {
			t.Fatal(rounds, n, err)
		}
	}
	count := 0
	if err := d(t.Context(), func(s inv.Step) (inv.Transition, error) {
		count++
		return inv.Transition{}, errors.New("expected host stop")
	}); err == nil || count != 1 {
		t.Fatal(err, count)
	}
}

func testDataset(t *testing.T, name string, d inv.Driver) {
	t.Helper()
	data, err := evals.Load()
	if err != nil {
		t.Fatal(err)
	}
	res, err := data.Evaluate(t.Context(), evals.Options{Runtime: evals.Runtime(name), Repeat: 1, Driver: d})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res.Rows {
		if !r.Passed || (r.Case != "cancel" && len(r.Steps) == 0) {
			t.Errorf("%s %s %s %v %v", name, r.Case, r.Stop, r.Issues, r.Steps)
		}
		if r.Case == "counter" && (len(r.Steps) != 9 || r.Steps[7].Node != "tools" || !slices.Equal(r.Steps[7].Tools, []string{"error_signals", "db_pool"})) {
			t.Error(r.Steps)
		}
	}
	s := res.Summary
	if s.Tasks != (evals.Ratio{Hit: 16, Total: 16}) || s.Tools != 49 || s.Models != 36 || s.Tokens != 7080 || s.MicroUSD != 21920 || s.MissingUsage != 1 {
		t.Error(s)
	}
}

func TestNativeToolsRejectMalformedBatch(t *testing.T) {
	for name, driver := range goDrivers(t) {
		for _, tools := range [][]string{nil, {"db_pool", "db_pool"}, {"db_pool", "error_signals", "scrape_status"}, {""}} {
			count := 0
			err := driver(t.Context(), func(s inv.Step) (inv.Transition, error) {
				count++
				if s.Node != "plan" {
					return inv.Transition{}, errors.New("invalid batch reached host")
				}
				return inv.Transition{Tools: tools}, nil
			})
			if err == nil || count != 1 {
				t.Error(name, tools, count, err)
			}
		}
	}
}

func TestGoFrameworks(t *testing.T) {
	for name, d := range goDrivers(t) {
		t.Run(name, func(t *testing.T) {
			testRoute(t, d)
			testDataset(t, name, d)
			var wg sync.WaitGroup
			for i := 0; i < 6; i++ {
				wg.Go(func() {
					got := 0
					err := d(t.Context(), func(s inv.Step) (inv.Transition, error) {
						got++
						if s.Round != 1 {
							return inv.Transition{}, errors.New("mixed tasks")
						}
						return inv.Transition{Tools: []string{"db_pool"}, Decision: "stop"}, nil
					})
					if err != nil || got != 3 {
						t.Error(err, got)
					}
				})
			}
			wg.Wait()
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if err := d(ctx, func(s inv.Step) (inv.Transition, error) { panic("called after cancellation") }); err == nil {
				t.Error("ignored cancellation")
			}
		})
	}
}
