package main

import (
	"context"
	"errors"
	"slices"

	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
)

const (
	maxSteps         = 20
	checkName        = "run_checks"
	checkDescription = "Execute the approved batch of one or two read-only checks for this round."
)

var errDriver = errors.New("invalid orchestration transition")

// 框架只能提交轮次和检查名称。主机、查询参数和采样窗口始终由 Go 宿主选择。
type checkArgs struct {
	Round int      `json:"round"`
	Tools []string `json:"tools"`
}

type receipt struct {
	Accepted bool `json:"accepted"`
}

func dispatch(ctx context.Context, advance inv.Advance, args checkArgs) (receipt, error) {
	if err := ctx.Err(); err != nil {
		return receipt{}, err
	}
	if args.Round < 1 || args.Round > 5 || len(args.Tools) < 1 || len(args.Tools) > 2 ||
		slices.Contains(args.Tools, "") || len(args.Tools) == 2 && args.Tools[0] == args.Tools[1] {
		return receipt{}, errDriver
	}
	// 参数形状通过后还要经过 drive 对轮次、顺序和实际授权列表的精确匹配。
	_, err := advance(inv.Step{Node: "tools", Round: args.Round, Tools: args.Tools})
	return receipt{Accepted: err == nil}, err
}
