// 第 6/8 课。只评测内置样本，不连接生产或云端模型。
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
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/chat"
	"github.com/kael777/agentforge/backend/investigator/internal/evals"
)

const usage = `go run ./cmd/l9 [--runtime both|direct|adk] [--case ID] [--repeat 1..10]
  [--demo omit|wrong-ref|overclaim] [--json|--jsonl]
  [--judge off|demo|http://127.0.0.1:PORT --judge-model NAME]
--demo 只改 counter 的候选报告。--judge demo 固定给满分，只有回环地址需要 --judge-model。`

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	cancel()
	os.Exit(code)
}

func run(ctx context.Context, args []string, out, terminal io.Writer) int {
	if slices.Equal(args, []string{"--help"}) {
		fmt.Fprintln(out, usage)
		return 0
	}
	f := flag.NewFlagSet("l9", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	var o evals.Options
	runtime := f.String("runtime", "both", "工具调度方式")
	f.StringVar(&o.Case, "case", "", "仅评测一道题")
	f.IntVar(&o.Repeat, "repeat", 1, "每题运行次数")
	f.StringVar(&o.Demo, "demo", "", "负对照")
	judge := f.String("judge", "off", "裁判模式或回环地址")
	model := f.String("judge-model", "", "本地模型名")
	jsonOut := f.Bool("json", false, "输出整份评测")
	jsonl := f.Bool("jsonl", false, "每次尝试一行")
	invalid := func() int { fmt.Fprintln(terminal, usage); return 2 }
	if f.Parse(args) != nil || f.NArg() != 0 || *jsonOut && *jsonl {
		return invalid()
	}
	if *judge == "off" || *judge == "demo" {
		if *model != "" {
			return invalid()
		}
		if *judge == "demo" {
			o.Judge = &evals.Judge{Provider: evals.DemoJudge{}, Model: "demo"}
		}
	} else {
		if !regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_./:-]{0,95}$`).MatchString(*model) || *model == "demo" {
			return invalid()
		}
		provider, err := chat.NewLocal(chat.OpenAI, *judge)
		if err != nil {
			return invalid()
		}
		o.Judge = &evals.Judge{Provider: provider, Model: *model}
	}
	d, err := evals.Load()
	if err != nil {
		fmt.Fprintln(terminal, "无法加载评测集")
		return 1
	}
	runtimes := []evals.Runtime{evals.Runtime(*runtime)}
	if *runtime == "both" {
		runtimes = []evals.Runtime{evals.Direct, evals.ADK}
	}
	var results []evals.Result
	code := 0
	for _, rt := range runtimes {
		o.Runtime = rt
		res, err := d.Evaluate(ctx, o)
		if ctx.Err() != nil {
			return 130
		}
		if errors.Is(err, evals.ErrOptions) {
			return invalid()
		}
		if err != nil {
			fmt.Fprintln(terminal, "评测未完成")
			return 1
		}
		results = append(results, res)
		s := res.Summary
		if s.Tasks.Hit != s.Tasks.Total {
			code = 3
		}
		if code == 0 && s.Judged.Hit != s.Judged.Total {
			code = 4
		}
	}
	enc := json.NewEncoder(out)
	switch {
	case *jsonOut:
		err = enc.Encode(results)
	case *jsonl:
		for _, r := range results {
			for _, row := range r.Rows {
				if enc.Encode(row) != nil {
					return 1
				}
			}
		}
	default:
		err = render(out, results)
	}
	if err != nil {
		return 1
	}
	return code
}

func ratio(r evals.Ratio) string {
	if r.Total == 0 {
		return "N/A"
	}
	return fmt.Sprintf("%d/%d (%.1f%%)", r.Hit, r.Total, 100*float64(r.Hit)/float64(r.Total))
}

func render(out io.Writer, results []evals.Result) error {
	var b strings.Builder
	for _, result := range results {
		first := result.Rows[0]
		fmt.Fprintf(&b, "\n评测集 v%d · %s · 离线调查\n", first.Version, result.Runtime)
		switch first.JudgeModel {
		case "demo":
			fmt.Fprintln(&b, "模拟裁判固定满分，仅演示接口")
		case "":
			fmt.Fprintln(&b, "语言质量裁判未启用")
		default:
			fmt.Fprintf(&b, "本地裁判 %s · 量表 v%d\n", first.JudgeModel, first.Rubric)
		}
		for _, r := range result.Rows {
			status := "PASS"
			if !r.Passed {
				status = "FAIL"
			}
			fmt.Fprintf(&b, "%s %-12s #%d %-18s 事实 %s · 覆盖 %s · 工具 %d · 模型 %d", status, r.Case, r.Trial, r.Stop, ratio(r.Precision), ratio(r.Coverage), r.Tools, r.Models)
			if r.Demo != "" {
				fmt.Fprintf(&b, " · 负对照 %s", r.Demo)
			}
			if !r.Passed {
				fmt.Fprintf(&b, " · %s", strings.Join(r.Issues, ", "))
			}
			if r.Opinion.Status == "scored" {
				fmt.Fprintf(&b, " · 清晰 %d/2 · 可操作 %d/2", *r.Opinion.Clarity, *r.Opinion.Actionability)
			} else if r.Opinion.Status != "off" {
				fmt.Fprintf(&b, " · 裁判 %s", r.Opinion.Status)
			}
			fmt.Fprintln(&b)
			if len(result.Rows) == 1 || !r.Passed {
				for _, check := range r.Checks {
					fmt.Fprintf(&b, "  %-11s %s", check.Status, check.Key)
					if len(check.Observed) > 0 {
						fmt.Fprintf(&b, " ← %s", strings.Join(check.Observed, ", "))
					}
					if check.Status != "supported" && len(check.Expected) > 0 {
						fmt.Fprintf(&b, " · 需要 %s", strings.Join(check.Expected, ", "))
					}
					fmt.Fprintln(&b)
				}
			}
		}
		s := result.Summary
		fmt.Fprintf(&b, "任务成功 %s · 调查报告 %s · 安全停止 %s\n事实准确率 %s · 必答覆盖率 %s\n",
			ratio(s.Tasks), ratio(s.Reports), ratio(s.Rejections), ratio(s.Precision), ratio(s.Coverage))
		label := "模拟费用"
		if s.MissingUsage+s.Unpriced > 0 {
			label = "模拟费用已知小计"
		}
		fmt.Fprintf(&b, "工具 %d · 模型 %d · 已知 %d tokens · %s $%d.%06d · 缺用量 %d · 未计价 %d · 调查总耗时 %s\n",
			s.Tools, s.Models, s.Tokens, label, s.MicroUSD/1_000_000, s.MicroUSD%1_000_000, s.MissingUsage, s.Unpriced, time.Duration(s.DurationNS))
		if first.JudgeModel != "" {
			fmt.Fprintf(&b, "裁判有效返回 %s · 清晰度得分 %s · 可操作性得分 %s\n", ratio(s.Judged), ratio(s.Clarity), ratio(s.Actionability))
		}
	}
	_, err := io.WriteString(out, b.String())
	return err
}
