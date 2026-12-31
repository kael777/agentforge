package investigation

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/diagnostics"
	"github.com/kael777/agentforge/backend/investigator/internal/evidence"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

type IncidentSource interface {
	diagnostics.IncidentReader
	Bind(context.Context, ops.Target, time.Duration) (ops.Scope, error)
}

type Workflow struct {
	Source      IncidentSource
	Model       agent.LLMProvider
	ModelName   string
	Parallelism int         // 默认 2，设为 1 可逐步调试
	Specialists Specialists // 可选。nil 沿用 L5 直接执行工具的路径
	Routing     *Routing    // 可选。启用 L5.2 后用于替换单模型规划
	Probes      Registry    // 可选。远程工具仍由宿主绑定范围、编译计划并核对证据。
}

type Round struct {
	Plan        Plan         `json:"plan"`
	Facts       []Fact       `json:"facts"`
	Review      Assessment   `json:"review"`
	Delegations []Delegation `json:"delegations,omitempty"`
}

type Report struct {
	Goal       Goal                `json:"goal"`
	Scope      ops.Scope           `json:"scope"`
	Rounds     []Round             `json:"rounds"`
	Evidence   []evidence.Evidence `json:"evidence"`
	Conclusion Assessment          `json:"conclusion"`
	Usage      Usage               `json:"usage"`
	StopReason string              `json:"stop_reason"`
	Chain      *CallChain          `json:"chain,omitempty"`
}

const incidentWindow = 15 * time.Minute

// Run 负责调度，所有可变状态只属于这次调查。跨轮串行，同轮允许并发。
func (w Workflow) Run(ctx context.Context, target ops.Target, goal Goal, limits Limits) (Report, error) {
	l, err := limits.resolve()
	validPlanner := w.Model != nil && strings.TrimSpace(w.ModelName) != ""
	if w.Routing != nil {
		validPlanner = w.Routing.valid()
	}
	if err != nil || l.MaxModelRetries != 0 || !validPlanner || w.Source == nil ||
		w.Parallelism < 0 || w.Parallelism > 2 || goal != Login && goal != Backup || !ops.ValidResourceName(target.Environment) || !ops.ValidResourceName(target.App) {
		return Report{StopReason: "invalid_request"}, stopError("invalid_request")
	}
	if w.Parallelism == 0 {
		w.Parallelism = 2
	}
	ctx, cancel := context.WithTimeout(ctx, l.Timeout)
	defer cancel()
	var s observations
	r := Report{Goal: goal}
	fail := func(err error) (Report, error) {
		r.StopReason = reason(err)
		r.Evidence = s.book.items
		r.Conclusion = s.assessment("incomplete", "调查中断，现有证据不足以完成判断。", "核对停止原因后再决定是否重新调查。")
		return r, err
	}
	if err := ctx.Err(); err != nil {
		return fail(err)
	}
	scope, err := w.Source.Bind(ctx, target, incidentWindow)
	if ctx.Err() != nil {
		return fail(ctx.Err())
	}
	if err != nil || scope.Target != target.Environment+"/"+target.App || scope.EndUTC.Sub(scope.StartUTC) != incidentWindow ||
		scope.Service == "" || len(scope.InstanceIDs) == 0 || len(scope.GatewayIDs) == 0 {
		return fail(stopError("scope_unavailable"))
	}
	r.Scope = scope.Clone()
	if w.Routing != nil {
		r.Chain = newChain()
	}
	s.book.scope = scope.Clone()
	registry := w.Probes
	if registry == nil {
		registry, err = diagnostics.IncidentTools(scope, w.Source)
		if err != nil {
			return fail(errTool)
		}
	}

	// 模型请求和工具执行期间清单可能变更。失去授权时不再发布此前的观测。
	checkScope := func() error {
		current, err := w.Source.Bind(ctx, target, incidentWindow)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || !sameScope(r.Scope, current) {
			s = observations{}
			r = Report{Goal: goal, Usage: r.Usage}
			return stopError("scope_unavailable")
		}
		return nil
	}
	frame := planningFrame{Goal: goal}
	for {
		frame.Remaining = l.MaxTurns - 1 - r.Usage.ToolCalls
		if frame.Remaining <= 0 {
			return fail(errLimit)
		}
		frame.Facts = s.facts
		var plan Plan
		var planErr error
		if w.Routing == nil {
			plan, planErr = w.plan(ctx, l, &r.Usage, frame)
		} else {
			plan, planErr = w.Routing.plan(ctx, l, &r, &s, frame.Remaining, checkScope)
		}
		if err := checkScope(); err != nil {
			return fail(err)
		}
		if planErr != nil {
			return fail(planErr)
		}
		batch, err := s.compile(goal, plan, frame.Remaining)
		if err != nil {
			return fail(err)
		}

		// 整批预扣。并行工作只写各自的结果槽，由协调器统一登记证据。
		r.Usage.ToolCalls += len(batch)
		results := w.executeBatch(ctx, &s, registry, batch, l.ToolTimeout)
		if err := checkScope(); err != nil {
			return fail(err)
		}
		before := len(s.facts)
		round := Round{Plan: plan}
		var firstErr error
		for i, result := range results {
			err := result.err
			if err == nil {
				err = s.accept(batch[i].Name, result.content, result.delegation)
			}
			if d := result.delegation; d != nil {
				if r.Chain != nil {
					d.PlannedBy = r.Chain.planner(len(r.Rounds)+1, batch[i].Name)
				}
				if err != nil {
					d.Signal = ""
					d.Failure = reason(err)
				} else {
					d.EvidenceID = s.facts[len(s.facts)-1].ID
				}
				round.Delegations = append(round.Delegations, *d)
			}
			if firstErr == nil {
				firstErr = err
			}
		}
		round.Facts = s.facts[before:]
		if firstErr != nil {
			failed, err := fail(firstErr)
			round.Review = failed.Conclusion
			failed.Rounds = append(failed.Rounds, round)
			return failed, err
		}
		round.Review = s.review(goal)
		r.Rounds = append(r.Rounds, round)
		if round.Review.Decision == "stop" {
			r.StopReason = "stop"
			r.Evidence = s.book.items
			r.Conclusion = round.Review
			return r, nil
		}
		frame.Review = &round.Review
	}
}

type probeResult struct {
	content    string
	err        error
	delegation *Delegation
}

func executeProbe(ctx context.Context, registry Registry, call agent.ToolCall) (string, error) {
	reply, err := registry.Execute(ctx, call)
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case errors.Is(err, context.Canceled):
		return "", context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return "", context.DeadlineExceeded
	case err != nil || reply.IsError || reply.ToolCallID != call.ID || reply.Name != call.Name:
		return "", errTool
	default:
		return reply.Content, nil
	}
}

func (w Workflow) executeBatch(ctx context.Context, s *observations, registry Registry, batch []agent.ToolCall, timeout time.Duration) []probeResult {
	results := make([]probeResult, len(batch))
	run := func(i int) {
		call := batch[i]
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		if w.Specialists != nil {
			results[i] = s.delegate(ctx, w.Specialists, registry, call)
		} else {
			results[i].content, results[i].err = executeProbe(ctx, registry, call)
		}
	}
	// compile 最多接受两项，因此没有额外排队的 goroutine。
	var wg sync.WaitGroup
	for i := range batch {
		if w.Parallelism == 1 {
			run(i)
		} else {
			wg.Go(func() { run(i) })
		}
	}
	wg.Wait()
	return results
}
