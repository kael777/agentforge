package investigation_test

import (
	"context"
	"errors"
	"testing"

	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
)

func TestDriverCannotSkipOrChangeChecks(t *testing.T) {
	for _, mode := range []string{"early", "swap", "round", "twice", "skip", "after", "changed", "abort"} {
		t.Run(mode, func(t *testing.T) {
			var retained inv.Advance
			drive := func(ctx context.Context, advance inv.Advance) error {
				retained = advance
				next, err := advance(inv.Step{Node: "plan", Round: 1})
				if err != nil || len(next.Tools) != 2 {
					t.Fatal(next, err)
				}
				action := inv.Step{Node: "tools", Round: 1, Tools: next.Tools}
				switch mode {
				case "early":
					return nil
				case "swap":
					action.Tools[0] = "restart"
				case "round":
					action.Round = 2
				case "skip":
					action.Node = "review"
				case "changed":
					action.Tools[0], action.Tools[1] = action.Tools[1], action.Tools[0]
				}
				_, _ = advance(action)
				if mode == "twice" {
					_, _ = advance(action)
				}
				_, _ = advance(inv.Step{Node: "review", Round: 1})
				if mode == "after" {
					_, _ = advance(inv.Step{Node: "plan", Round: 2})
				}
				if mode == "abort" {
					return errors.New("sensitive driver error")
				}
				return nil // 即使框架吞掉错误，宿主仍然拒绝。
			}
			result, err := classroom("gap").RunDriven(t.Context(), shop, inv.Login, inv.Limits{}, drive)
			if err == nil || result.StopReason != "invalid_response" {
				t.Fatal(result, err)
			}
			executed := 0
			if mode == "after" || mode == "abort" || mode == "twice" {
				executed = 2
			}
			if result.Usage.ToolCalls != executed {
				t.Fatal(result.Usage)
			}
			if _, err = retained(inv.Step{Node: "plan", Round: 1}); err == nil {
				t.Fatal("late callback")
			}
		})
	}
}

func TestDriverKeepsHostStopReason(t *testing.T) {
	w := routed("counter")
	w.Routing.MaxCalls = 1
	result, err := w.RunDriven(t.Context(), shop, inv.Login, inv.Limits{}, func(ctx context.Context, step inv.Advance) error {
		for i := 1; i <= 3; i++ {
			p, err := step(inv.Step{Node: "plan", Round: i})
			if err != nil {
				return errors.New("wrapped by runtime")
			}
			if _, err = step(inv.Step{Node: "tools", Round: i, Tools: p.Tools}); err != nil {
				return err
			}
			if _, err = step(inv.Step{Node: "review", Round: i}); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil || result.StopReason != "model_limit" || result.Usage.ToolCalls != 3 {
		t.Fatal(result, err)
	}
}
