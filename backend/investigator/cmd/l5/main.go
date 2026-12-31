// L5 用同一组只读工具比较两种排障规划策略，只读取嵌入的教学样本。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	"github.com/kael777/agentforge/backend/investigator/internal/adkrun"
	"github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

const usage = "go run ./cmd/l5 [--supervisor] [--routing auto|cycle [--max-depth 1..4] [--model-budget 1..6]] [--case pool|counter|429|gap|idle|quiet|logs-down|backup] [--strategy batch|staged] [--parallel 1|2] [--budget 1..5] [--json] demo/shop|demo/blog"

func run(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("l5", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	scenario := fs.String("case", "pool", "合成故障")
	parallel := fs.Int("parallel", 2, "同时执行的查询上限")
	strategy := fs.String("strategy", "batch", "并行验证或分步验证")
	budget := fs.Int("budget", 5, "只读工具申请总数上限")
	asJSON := fs.Bool("json", false, "打印结构化报告")
	supervised := fs.Bool("supervisor", false, "L5.1 由 Supervisor 委派给独立的 ADK 专家")
	routing := fs.String("routing", "", "L5.2 自动路由或循环演练")
	depth := fs.Int("max-depth", 3, "单轮规划调用链最大深度")
	calls := fs.Int("model-budget", 6, "整次调查的模型调用上限")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, err = fmt.Fprintln(out, usage)
			return err
		}
		return errors.New(usage)
	}
	if fs.NArg() != 1 || *parallel < 1 || *parallel > 2 || *budget < 1 || *budget > 5 || *strategy != "batch" && *strategy != "staged" {
		return errors.New(usage)
	}
	target, err := ops.ParseTarget(fs.Arg(0))
	if err != nil || !(source.Fixture{}).Allows(target) {
		return errors.New(usage)
	}
	goal := investigation.Login
	question := "用户反馈登录异常，最近 15 分钟有哪些证据？"
	if *scenario == "backup" {
		goal = investigation.Backup
		question = "目标应用的备份是否超期？"
	}
	w := investigation.Workflow{
		Source: source.DemoIncident(*scenario), Model: investigation.OfflinePlanner{Staged: *strategy == "staged"},
		ModelName: "offline", Parallelism: *parallel,
	}
	if *supervised {
		w.Specialists = adkrun.Specialists{}
	}
	if *routing != "" {
		if *routing != "auto" && *routing != "cycle" || *depth < 1 || *depth > 4 || *calls < 1 || *calls > 6 {
			return errors.New(usage)
		}
		if *routing == "cycle" && (target.App != "shop" || *scenario != "pool" && *scenario != "counter" && *scenario != "logs-down") {
			return errors.New("循环演练需要使用 demo/shop 的 pool、counter 或 logs-down 样本")
		}
		w.Specialists = adkrun.Specialists{}
		w.Routing = investigation.LabRouting(*strategy == "staged", *routing == "cycle")
		w.Routing.MaxDepth = *depth
		w.Routing.MaxCalls = *calls
	} else {
		var invalid bool
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "max-depth" || f.Name == "model-budget" || f.Name == "routing" {
				invalid = true
			}
		})
		if invalid {
			return errors.New(usage)
		}
	}
	report, err := w.Run(ctx, target, goal, investigation.Limits{MaxTurns: *budget + 1})
	if err != nil && report.Scope.Target == "" {
		return err
	}
	if *asJSON {
		if writeErr := json.NewEncoder(out).Encode(report); writeErr != nil {
			return writeErr
		}
	} else {
		if writeErr := render(out, report, question); writeErr != nil {
			return writeErr
		}
	}
	return err
}

func render(out io.Writer, r investigation.Report, question string) error {
	var b strings.Builder
	lesson := "L5"
	if len(r.Rounds) > 0 && len(r.Rounds[0].Delegations) > 0 {
		lesson = "L5.1 · Supervisor + ADK Go"
	}
	if r.Chain != nil {
		lesson = "L5.2 · 多模型路由 + Supervisor"
	}
	fmt.Fprintf(&b, "%s · 离线样本 · %s · %s 至 %s UTC\n%s\n", lesson, r.Scope.Target, r.Scope.StartUTC.Format("2006-01-02 15:04"), r.Scope.EndUTC.Format("15:04"), question)
	if r.Chain != nil {
		fmt.Fprintln(&b, "[规划调用链]", r.Chain.TraceID)
		for _, h := range r.Chain.Hops {
			model := h.Model
			if h.Tier == "rules" {
				model = "Go 规则"
			} else if !h.Called {
				model += "，未调用"
			}
			fmt.Fprintf(&b, "  第%d轮 %s%s %s/%s · %s → %s\n", h.Round, strings.Repeat("  ", max(0, h.Depth-1)), h.ID, h.Role, h.Objective, model, h.Outcome)
		}
	}
	for i, round := range r.Rounds {
		fmt.Fprintf(&b, "\n[%d Planning] %s · %s\n", i+1, round.Plan.Hypothesis, strings.Join(round.Plan.Steps, " + "))
		for _, d := range round.Delegations {
			fmt.Fprintf(&b, "  Supervisor → %s · %s", d.Role, d.Objective)
			if d.PlannedBy != "" {
				fmt.Fprint(&b, " · ", d.PlannedBy)
			}
			if d.Prior != "" {
				fmt.Fprint(&b, " · 上次信号 ", d.Prior)
			}
			if d.Failure != "" {
				fmt.Fprintln(&b, " →", d.Failure)
			} else {
				fmt.Fprintln(&b, " →", d.Signal, d.EvidenceID)
			}
		}
		for _, f := range round.Facts {
			fmt.Fprintf(&b, "  %s  %s  %s\n", f.ID, f.Tool, f.Summary)
		}
		a := round.Review
		fmt.Fprintf(&b, "[Reflection] %s · %s [%s]\n", a.Decision, a.Reason, strings.Join(a.Refs, ", "))
		for _, group := range []struct {
			label string
			refs  []string
		}{
			{"支持线索", a.Supports}, {"反证", a.Against}, {"缺口", a.Gaps},
		} {
			if len(group.refs) > 0 {
				fmt.Fprintln(&b, "  "+group.label, strings.Join(group.refs, ", "))
			}
		}
		if a.Decision == "replan" {
			fmt.Fprintln(&b, "  待验证", a.Next)
		}
	}
	a := r.Conclusion
	fmt.Fprintf(&b, "\n[结论] %s · %s\n", a.Verdict, r.StopReason)
	if r.StopReason != "stop" {
		fmt.Fprintln(&b, a.Reason)
	}
	fmt.Fprintln(&b, "[下一步]", a.Next)
	if r.Chain != nil {
		fmt.Fprintf(&b, "规划模型调用 %d 次，工具申请 %d 次，证据 %d 份\n", r.Usage.ModelCalls, r.Usage.ToolCalls, len(r.Evidence))
	} else {
		fmt.Fprintf(&b, "规划 %d 次，工具申请 %d 次，证据 %d 份\n", r.Usage.ModelCalls, r.Usage.ToolCalls, len(r.Evidence))
	}
	_, err := io.WriteString(out, b.String())
	return err
}
