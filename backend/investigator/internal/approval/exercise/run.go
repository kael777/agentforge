// Package exercise 复用 L7 的本地人工审批演练，终端输入和追踪数据分开。
package exercise

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/approval"
	"github.com/kael777/agentforge/backend/investigator/internal/telemetry"
)

func Run(ctx context.Context, scene string, in io.Reader, out io.Writer) (outcome string) {
	ctx, span := telemetry.Start(ctx, "approval", "")
	defer func() { span.End(outcome) }()
	demo := scenario{name: scene}
	lab := approval.NewLab(demo.now, demo.read, demo.allowed)

	perform(ctx, &demo, lab, in, out)
	events := lab.History()
	show(out, events)
	if ctx.Err() != nil {
		return telemetry.Outcome(ctx.Err())
	}
	if len(events) == 0 {
		return "error"
	}
	return events[len(events)-1].Reason
}

func perform(ctx context.Context, demo *scenario, lab *approval.Lab, in io.Reader, out io.Writer) {
	fmt.Fprintln(out, "[离线模拟] 仅记录决策，不连接主机，不执行重启。")
	p, err := proposal(ctx, lab.Proposer(), demo.name == "injection")
	if err != nil {
		return
	}
	fmt.Fprintf(out, "ID=%s\n申请人 agent · %s %s / %s / %s · 清单 v%d\n", p.ID, p.Action, p.Target, p.Service, p.Instance, p.Revision)
	fmt.Fprintf(out, "网关 %d 个 · 预计保留 %d 个就绪副本 · MinReady=%d\n", p.Gateways, p.Remaining, p.MinReady)
	fmt.Fprintf(out, "申请截止 %s · 批准有效期最多 2 分钟 · 仅一次\n", p.Deadline.Format(time.RFC3339))
	fmt.Fprintf(out, "输入 approve %s 批准本次模拟，输入 reject 或其他内容拒绝。\n", p.ID)
	response := confirm(ctx, in, p)
	if response != "approve "+p.ID {
		if response == "reject" {
			lab.Reject(p.ID)
		} else {
			lab.Dismiss(p.ID)
		}

		return
	}
	if lab.Approve(p.ID) != nil {
		return
	}
	demo.advance()
	if demo.name == "revoked" {
		lab.Revoke(p.ID)
		return
	}
	checkCtx, check := telemetry.Start(ctx, "preflight", "")
	if err = lab.Simulate(checkCtx, p.ID); err != nil {
		check.End(err.Error())
		return
	}
	check.End("ok")
}

// 仅接受当前 ID 的整行确认。空输入、超长输入、超时或取消一律不能批准。
func confirm(ctx context.Context, in io.Reader, p approval.Plan) string {
	ctx, cancel := context.WithDeadline(ctx, p.Deadline)
	defer cancel()
	answer := make(chan string, 1)
	go func() {
		line, err := bufio.NewReaderSize(in, 128).ReadSlice('\n')
		if err != nil {
			answer <- ""
			return
		}
		answer <- strings.TrimSuffix(strings.TrimSuffix(string(line), "\n"), "\r")
	}()
	select {
	case <-ctx.Done():
		return ""
	case line := <-answer:
		if ctx.Err() != nil {
			return ""
		}
		return line
	}
}

func show(out io.Writer, events []approval.Event) {
	for _, e := range events {
		fmt.Fprintf(out, "[%s] %s · %s · %s", e.State, e.At.Format("15:04:05"), e.Actor, e.Reason)
		if e.State == "approved" {
			fmt.Fprintf(out, " · 截止 %s", e.ExpiresAt.Format(time.RFC3339))
		}
		if !e.CheckedAt.IsZero() {
			fmt.Fprintf(out, " · 剩余就绪 %d → %d · MinReady=%d", e.Remaining, e.CheckedRemaining, e.MinReady)
		}
		fmt.Fprintln(out)
	}
}
