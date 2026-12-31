package investigation

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/diagnostics"
	"github.com/kael777/agentforge/backend/investigator/internal/evidence"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/telemetry"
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
	Steps      []Step              `json:"-"` // 只记录通过顺序校验的外部编排请求
	RunID      string              `json:"-"` // 属于本次宿主运行，仅由 L6 对外报告公开。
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
	return w.RunDriven(ctx, target, goal, limits, nil)
}

// RunDriven 允许课堂框架调度三个阶段，执行权限留在当前调用的闭包内。
func (w Workflow) RunDriven(ctx context.Context, target ops.Target, goal Goal, limits Limits, driver Driver) (result Report, runErr error) {
	ctx, span := telemetry.Start(ctx, "supervisor", "")
	defer func() { span.End(result.StopReason) }()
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
		if id := telemetry.ID(ctx); id != "" {
			r.Chain.TraceID = id
		}
	}
	r.RunID = uuid.NewString()
	s.book = ledger{scope: scope.Clone(), runID: r.RunID}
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
	var plan Plan
	var batch []agent.ToolCall
	var results []probeResult
	err = drive(ctx, driver, func(step Step) (Transition, error) {
		if driver != nil {
			r.Steps = append(r.Steps, step)
		}
		switch step.Node {
		case "plan":
			frame.Remaining = l.MaxTurns - 1 - r.Usage.ToolCalls
			if frame.Remaining <= 0 {
				return Transition{}, errLimit
			}
			frame.Facts = s.facts
			var planErr error
			if w.Routing == nil {
				plan, planErr = w.plan(ctx, l, &r.Usage, frame)
			} else {
				plan, planErr = w.Routing.plan(ctx, l, &r, &s, frame.Remaining, checkScope)
			}
			if err := checkScope(); err != nil {
				return Transition{}, err
			}
			if planErr != nil {
				return Transition{}, planErr
			}
			var compileErr error
			batch, compileErr = s.compile(goal, plan, frame.Remaining)
			if compileErr != nil {
				return Transition{}, compileErr
			}
			names := make([]string, len(batch))
			for i, call := range batch {
				names[i] = call.Name
			}
			return Transition{Tools: names}, nil
		case "tools":
			// 外部编排可能在规划后暂停。执行前再次核对范围。
			if driver != nil {
				if err := checkScope(); err != nil {
					return Transition{}, err
				}
			}
			r.Usage.ToolCalls += len(batch)
			results = w.executeBatch(ctx, &s, registry, batch, l.ToolTimeout, r.Chain, len(r.Rounds)+1)
			return Transition{}, nil
		case "review":
			if err := checkScope(); err != nil {
				return Transition{}, err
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
				round.Review = s.assessment("incomplete", "调查中断，现有证据不足以完成判断。", "核对停止原因后再决定是否重新调查。")
				r.Rounds = append(r.Rounds, round)
				return Transition{}, firstErr
			}
			round.Review = s.review(goal)
			r.Rounds = append(r.Rounds, round)
			frame.Review = &round.Review
			return Transition{Decision: round.Review.Decision}, nil
		default:
			return Transition{}, errResponse
		}
	})
	if err != nil {
		return fail(err)
	}
	if driver != nil {
		if err := checkScope(); err != nil {
			return fail(err)
		}
	}
	r.StopReason = "stop"
	r.Evidence = s.book.items
	r.Conclusion = *frame.Review
	return r, nil
}

type probeResult struct {
	content    string
	err        error
	delegation *Delegation
}

func executeProbe(ctx context.Context, registry Registry, call agent.ToolCall) (string, error) {
	reply, err := executeRegistry(ctx, registry, call)
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case errors.Is(err, context.Canceled):
		return "", context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return "", context.DeadlineExceeded
	case err != nil:
		return "", errTool
	default:
		return reply.Content, nil
	}
}

func (w Workflow) executeBatch(ctx context.Context, s *observations, registry Registry, batch []agent.ToolCall, timeout time.Duration, chain *CallChain, round int) []probeResult {
	results := make([]probeResult, len(batch))
	run := func(i int) {
		call := batch[i]
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		if w.Specialists != nil {
			var planner string
			if chain != nil {
				planner = chain.planner(round, call.Name)
			}
			results[i] = s.delegate(ctx, w.Specialists, registry, call, planner)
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
