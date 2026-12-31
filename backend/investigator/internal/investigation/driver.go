package investigation

import (
	"context"
	"slices"
	"sync"
)

// Driver 负责调度。宿主保管目标、工具参数和证据。每次回调用完即失效。
type Driver func(context.Context, Advance) error
type Advance func(Step) (Transition, error)

type Step struct {
	Node  string   `json:"node"`
	Round int      `json:"round"`
	Tools []string `json:"tools,omitempty"`
}

type Transition struct {
	Tools    []string `json:"tools,omitempty"`
	Decision string   `json:"decision,omitempty"`
}

// 默认循环仍用于前面各课。三个框架各自实现相同的调度契约。
func sequential(ctx context.Context, advance Advance) error {
	for n := 1; ; n++ {
		plan, err := advance(Step{Node: "plan", Round: n})
		if err != nil {
			return err
		}
		if _, err = advance(Step{Node: "tools", Round: n, Tools: plan.Tools}); err != nil {
			return err
		}
		review, err := advance(Step{Node: "review", Round: n})
		if err != nil || review.Decision == "stop" {
			return err
		}
	}
}

// 仅在正确轮次接受规划过的工具批次。框架包装或吞掉错误时仍以宿主记录为准。
func drive(ctx context.Context, driver Driver, run func(Step) (Transition, error)) error {
	if driver == nil {
		driver = sequential
	}
	expected := Step{Node: "plan", Round: 1}
	var mu sync.Mutex
	var failure error
	closed := false
	advance := func(s Step) (Transition, error) {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return Transition{}, errResponse
		}
		if failure != nil {
			return Transition{}, failure
		}
		if err := ctx.Err(); err != nil {
			failure = err
			return Transition{}, err
		}
		if expected.Node == "" || s.Node != expected.Node || s.Round != expected.Round || !slices.Equal(s.Tools, expected.Tools) {
			failure = errResponse
			return Transition{}, failure
		}
		reply, err := run(expected)
		if err != nil {
			failure = err
			return Transition{}, err
		}
		switch s.Node {
		case "plan":
			expected = Step{Node: "tools", Round: s.Round, Tools: slices.Clone(reply.Tools)}
		case "tools":
			expected = Step{Node: "review", Round: s.Round}
		case "review":
			if reply.Decision == "stop" {
				expected = Step{}
			} else {
				expected = Step{Node: "plan", Round: s.Round + 1}
			}
		}
		return reply, nil
	}
	err := driver(ctx, advance)
	mu.Lock()
	defer mu.Unlock()
	closed = true
	if failure != nil {
		return failure
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || expected.Node != "" {
		return errResponse
	}
	return nil
}
