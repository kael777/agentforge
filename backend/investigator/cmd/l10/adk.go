package main

import (
	"context"
	"errors"
	"iter"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool/functiontool"
	"google.golang.org/genai"

	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
)

// functiontool.New 的返回类型只暴露工具元数据。自定义 Agent 通过 Run 主动调用。
type runnable interface {
	Run(agent.Context, any) (map[string]any, error)
}

// 每个任务独立的内存会话。每次 Runner 调用从会话读一条待办，提交下一条的状态增量。
func runADK(ctx context.Context, advance inv.Advance) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	checks, err := functiontool.New(functiontool.Config{Name: checkName, Description: checkDescription}, func(ctx agent.Context, args checkArgs) (receipt, error) {
		return dispatch(ctx, advance, args)
	})
	if err != nil {
		return err
	}
	executor, ok := checks.(runnable)
	if !ok {
		return errDriver
	}
	worker, err := agent.New(agent.Config{
		Name: "investigator",
		Run: func(ic agent.InvocationContext) iter.Seq2[*session.Event, error] {
			return func(yield func(*session.Event, error) bool) {
				step := inv.Step{Node: "plan", Round: 1}
				if v, err := ic.Session().State().Get("next"); err == nil {
					var ok bool
					if step, ok = v.(inv.Step); !ok {
						yield(nil, errDriver)
						return
					}
				} else if !errors.Is(err, session.ErrStateKeyNotExist) {
					yield(nil, err)
					return
				}
				var result inv.Transition
				var err error
				if step.Node == "tools" {
					toolCtx := agent.NewToolContext(ic, ic.InvocationID(), nil, nil)
					reply, execErr := executor.Run(toolCtx, map[string]any{"round": step.Round, "tools": step.Tools})
					if execErr != nil {
						err = execErr
					} else if reply["accepted"] != true {
						err = errDriver
					}
				} else {
					result, err = advance(step)
				}
				if err != nil {
					yield(nil, err)
					return
				}
				next := inv.Step{Round: step.Round}
				switch step.Node {
				case "plan":
					next.Node, next.Tools = "tools", result.Tools
				case "tools":
					next.Node = "review"
				case "review":
					switch result.Decision {
					case "stop":
						next.Node = "done"
					case "replan":
						next.Node = "plan"
						next.Round++
					default:
						yield(nil, errDriver)
						return
					}
				default:
					yield(nil, errDriver)
					return
				}
				event := session.NewEvent(ic, ic.InvocationID())
				event.Author = ic.Agent().Name()
				event.Actions.StateDelta = map[string]any{"next": next}
				event.Content = genai.NewContentFromText(next.Node, genai.RoleModel)
				yield(event, nil)
			}
		},
	})
	if err != nil {
		return err
	}
	runtime, err := runner.New(runner.Config{AppName: "l10", Agent: worker, SessionService: session.InMemoryService(), AutoCreateSession: true})
	if err != nil {
		return err
	}
	for range maxSteps {
		if err := ctx.Err(); err != nil {
			return err
		}
		done := false
		for event, err := range runtime.Run(ctx, "lab", "task", genai.NewContentFromText("advance", genai.RoleUser), agent.RunConfig{}) {
			if err != nil {
				return err
			}
			if event == nil || event.ErrorCode != "" {
				return errDriver
			}
			if next, ok := event.Actions.StateDelta["next"].(inv.Step); ok && next.Node == "done" {
				done = true
			}
		}
		if done {
			return nil
		}
	}
	return errDriver
}
