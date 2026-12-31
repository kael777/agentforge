package main

import (
	"context"
	"fmt"
	"slices"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/chat"
	"github.com/kael777/agentforge/backend/investigator/internal/evals"
)

type control struct {
	Case   string `json:"case"`
	Trial  int    `json:"trial"`
	Stop   string `json:"stop"`
	Passed bool   `json:"passed"`
}

type side struct {
	Vendor     chat.Vendor `json:"vendor"`
	Model      string      `json:"model"`
	Tasks      evals.Ratio `json:"task_success"`
	Facts      evals.Ratio `json:"fact_precision"`
	Coverage   evals.Ratio `json:"required_coverage"`
	Calls      int         `json:"model_calls"`
	Tools      int         `json:"tool_calls"`
	Tokens     int64       `json:"known_tokens"`
	Missing    int         `json:"missing_usage"`
	DurationNS int64       `json:"duration_ns"`
	Trials     []trial     `json:"trials"`
}

type experiment struct {
	Mode         string    `json:"mode"`
	Dataset      int       `json:"dataset_version"`
	Prompt       string    `json:"prompt_version"`
	Limit        int       `json:"max_calls_per_vendor"`
	Planned      int       `json:"trials_per_vendor"`
	Interruption string    `json:"interruption,omitempty"`
	Complete     bool      `json:"complete"`
	Sides        []side    `json:"providers"`
	Controls     []control `json:"offline_controls"`
	Differences  []string  `json:"different_outcomes"`
}

func (s *side) add(t trial) {
	s.Trials = append(s.Trials, t)
	s.Tasks.Total++
	if t.Passed {
		s.Tasks.Hit++
	}
	s.Facts.Hit += t.Precision.Hit
	s.Facts.Total += t.Precision.Total
	s.Coverage.Hit += t.Coverage.Hit
	s.Coverage.Total += t.Coverage.Total
	s.Calls += t.Calls
	s.Tools += t.Tools
	s.Tokens += t.Tokens
	s.Missing += t.Missing
	s.DurationNS += t.DurationNS
}

type config struct {
	vendors       []chat.Vendor
	selected      string
	repeat, limit int
	live          bool
}

type connector func(chat.Vendor, bool) (agent.LLMProvider, func(), error)

// 预检范围与总预算，再初始化全部客户端。缺少第二家的密钥时也不会向第一家发请求。
func runExperiment(ctx context.Context, d evals.Dataset, cfg config, open connector) (experiment, error) {
	e := experiment{Dataset: d.Version, Prompt: promptVersion, Mode: "loopback", Differences: []string{}}
	var tasks, controls []evals.Case
	for _, c := range d.Cases {
		if cfg.selected != "all" && cfg.selected != c.ID {
			continue
		}
		if c.Input.Fault == "" {
			tasks = append(tasks, c)
		} else {
			controls = append(controls, c)
		}
	}
	if len(tasks) == 0 || cfg.repeat < 1 || cfg.repeat > 3 || len(cfg.vendors) == 0 || len(cfg.vendors) > 2 {
		return e, evals.ErrOptions
	}
	e.Planned = len(tasks) * cfg.repeat
	e.Limit = e.Planned * perTrial
	if cfg.live {
		// 只允许明确指定的最坏情况上限，避免从单题误切到全套。
		if cfg.limit != e.Limit {
			return e, evals.ErrOptions
		}
		e.Mode = "live"
	} else if cfg.limit != 0 {
		return e, evals.ErrOptions
	}
	var clients []*meter
	for _, v := range cfg.vendors {
		p, close, err := open(v, cfg.live)
		if err != nil {
			return e, err
		}
		defer close()
		clients = append(clients, &meter{provider: p, remaining: e.Limit})
		e.Sides = append(e.Sides, side{Vendor: v, Model: model(v)})
	}
	// 六个故障由宿主在本地注入，每轮只验证一次，不混入任何一家的模型得分。
	for _, c := range controls {
		for n := 1; n <= cfg.repeat; n++ {
			if err := ctx.Err(); err != nil {
				return e, err
			}
			a := evals.Investigate(ctx, c.Input, evals.Direct)
			grade := d.Grade(c, a)
			e.Controls = append(e.Controls, control{Case: c.ID, Trial: n, Stop: a.Stop, Passed: grade.Passed})
			if !grade.Passed {
				e.Interruption = "control_failed"
				return e, nil
			}
		}
	}
	for i, c := range tasks {
		for n := 1; n <= cfg.repeat; n++ {
			// AB / BA 交替，降低固定顺序与短时负载的影响。
			order := []int{0}
			if len(clients) == 2 {
				order = append(order, 1)
				if (i+n)%2 == 0 {
					slices.Reverse(order)
				}
			}
			for _, idx := range order {
				if err := ctx.Err(); err != nil {
					return e, err
				}
				s := &e.Sides[idx]
				t := investigate(ctx, d, c, n, s.Model, clients[idx])
				s.add(t)
				if err := ctx.Err(); err != nil {
					return e, err
				}
				if clients[idx].failure != "" {
					e.Interruption = clients[idx].failure
					return e, nil
				}
				if t.Stop == "deadline" {
					e.Interruption = "deadline"
					return e, nil
				}
			}
			if len(order) == 2 {
				k := len(e.Sides[0].Trials) - 1
				a, b := e.Sides[0].Trials[k], e.Sides[1].Trials[k]
				if a.Passed != b.Passed || a.Stop != b.Stop || a.Verdict != b.Verdict || a.Precision != b.Precision || a.Coverage != b.Coverage || !slices.Equal(a.Issues, b.Issues) {
					e.Differences = append(e.Differences, fmt.Sprintf("%s#%d", c.ID, n))
				}
			}
		}
	}
	e.Complete = true
	return e, nil
}
