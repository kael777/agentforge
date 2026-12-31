package main

import (
	"context"
	"encoding/json"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
	"github.com/cloudwego/eino/compose"

	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
)

// 图可以复用。回调随本次 Invoke 传入，轮次和待查工具存在本次图运行的局部状态中。
type packet struct {
	advance  inv.Advance
	checks   tool.InvokableTool
	decision string
}

type graphState struct {
	round   int
	pending []string
}

func newEino(ctx context.Context) (inv.Driver, error) {
	g := compose.NewGraph[packet, packet](compose.WithGenLocalState(func(context.Context) *graphState {
		return &graphState{}
	}))
	for _, node := range []string{"plan", "tools", "review"} {
		op := compose.InvokableLambda(func(ctx context.Context, p packet) (packet, error) {
			err := compose.ProcessState(ctx, func(_ context.Context, s *graphState) error {
				if node == "plan" {
					s.round++
				}
				if node == "tools" {
					raw, err := json.Marshal(checkArgs{Round: s.round, Tools: s.pending})
					if err != nil {
						return err
					}
					answer, err := p.checks.InvokableRun(ctx, string(raw))
					if err != nil {
						return err
					}
					var result receipt
					if json.Unmarshal([]byte(answer), &result) != nil || !result.Accepted {
						return errDriver
					}
					s.pending = nil
					return nil
				}
				r, err := p.advance(inv.Step{Node: node, Round: s.round})
				if err != nil {
					return err
				}
				s.pending = r.Tools
				p.decision = r.Decision
				return nil
			})
			return p, err
		})
		if err := g.AddLambdaNode(node, op); err != nil {
			return nil, err
		}
	}
	for _, edge := range [][2]string{{compose.START, "plan"}, {"plan", "tools"}, {"tools", "review"}} {
		if err := g.AddEdge(edge[0], edge[1]); err != nil {
			return nil, err
		}
	}
	branch := compose.NewGraphBranch(func(ctx context.Context, p packet) (string, error) {
		switch p.decision {
		case "stop":
			return compose.END, nil
		case "replan":
			return "plan", nil
		default:
			return "", errDriver
		}
	}, map[string]bool{compose.END: true, "plan": true})
	if err := g.AddBranch("review", branch); err != nil {
		return nil, err
	}
	graph, err := g.Compile(ctx, compose.WithMaxRunSteps(maxSteps))
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, advance inv.Advance) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		checks, err := utils.InferTool(checkName, checkDescription, func(ctx context.Context, args checkArgs) (receipt, error) {
			return dispatch(ctx, advance, args)
		})
		if err != nil {
			return err
		}
		out, err := graph.Invoke(ctx, packet{advance: advance, checks: checks})
		if err != nil {
			return err
		}
		if out.decision != "stop" {
			return errDriver
		}
		return nil
	}, nil
}
