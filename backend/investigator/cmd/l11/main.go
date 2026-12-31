// 第 8/8 课，模型选择只读检查。默认在回环接口运行两种协议。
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
	"slices"
	"strings"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/chat"
	"github.com/kael777/agentforge/backend/investigator/internal/evals"
)

const usage = `go run ./cmd/l11 [--provider both|deepseek|openai] [--case ID|all] [--repeat 1..3] [--json]
默认在本机模拟两家 API。--live 会发送合成观测并可能计费，须同时指定 --max-calls 每家请求上限。
单题每轮每家 6 次，all 每轮每家 60 次。例：--live --provider both --case counter --max-calls 6`

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	cancel()
	os.Exit(code)
}

func run(ctx context.Context, args []string, out, diag io.Writer) int {
	if ctx.Err() != nil {
		return 130
	}
	if slices.Equal(args, []string{"--help"}) {
		fmt.Fprintln(out, usage)
		return 0
	}
	var c config
	f := flag.NewFlagSet("l11", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	v := f.String("provider", "both", "供应商")
	f.StringVar(&c.selected, "case", "all", "合成调查样本")
	f.IntVar(&c.repeat, "repeat", 1, "每题次数")
	f.BoolVar(&c.live, "live", false, "真实模型，可能计费")
	f.IntVar(&c.limit, "max-calls", 0, "每家请求上限")
	asJSON := f.Bool("json", false, "结构化结果")
	if f.Parse(args) != nil || f.NArg() != 0 {
		fmt.Fprintln(diag, usage)
		return 2
	}
	switch *v {
	case "both":
		c.vendors = []chat.Vendor{chat.DeepSeek, chat.OpenAI}
	case "deepseek", "openai":
		c.vendors = []chat.Vendor{chat.Vendor(*v)}
	default:
		fmt.Fprintln(diag, usage)
		return 2
	}
	d, err := evals.Load()
	if err != nil {
		fmt.Fprintln(diag, "评测集校验失败")
		return 1
	}
	result, err := runExperiment(ctx, d, c, connect)
	if ctx.Err() != nil {
		return 130
	}
	if errors.Is(err, evals.ErrOptions) {
		fmt.Fprintln(diag, usage)
		return 2
	}
	if errors.Is(err, chat.ErrMissingKey) {
		fmt.Fprintln(diag, "请核对所选供应商的 DEEPSEEK_API_KEY / OPENAI_API_KEY。未发送请求。")
		return 1
	}
	if err != nil {
		fmt.Fprintln(diag, "实验初始化失败")
		return 1
	}
	if *asJSON {
		err = json.NewEncoder(out).Encode(result)
	} else {
		err = render(out, result)
	}
	if err != nil {
		return 1
	}
	if !result.Complete {
		fmt.Fprintf(diag, "实验中断（%s），已保留部分结果。请检查本地对照、网络或供应商状态。\n", result.Interruption)
		return 4
	}
	for _, s := range result.Sides {
		if s.Tasks.Hit != s.Tasks.Total {
			return 3
		}
	}
	return 0
}

func ratio(r evals.Ratio) string {
	if r.Total == 0 {
		return "N/A"
	}
	return fmt.Sprintf("%d/%d", r.Hit, r.Total)
}

func render(out io.Writer, e experiment) error {
	var b strings.Builder
	if e.Mode == "live" {
		fmt.Fprintln(&b, "真实模型 · 合成观测 · 用量按 API 返回统计，未计价")
	} else {
		fmt.Fprintln(&b, "本机 HTTP 模拟 · 合成观测与模拟 Token · 未调用云端模型")
	}
	fmt.Fprintf(&b, "评测集 v%d · %s · 计划每家 %d 次调查，上限 %d 次请求\n", e.Dataset, e.Prompt, e.Planned, e.Limit)
	for _, s := range e.Sides {
		fmt.Fprintf(&b, "\n%s / %s · 任务 %s · 事实 %s · 覆盖 %s\n", s.Vendor, s.Model, ratio(s.Tasks), ratio(s.Facts), ratio(s.Coverage))
		fmt.Fprintf(&b, "请求 %d · 工具 %d · 已知 %d tokens · 缺用量 %d · 调查总耗时 %s\n", s.Calls, s.Tools, s.Tokens, s.Missing, time.Duration(s.DurationNS))
		for _, r := range s.Trials {
			status := "PASS"
			if !r.Passed {
				status = "FAIL"
			}
			fmt.Fprintf(&b, "%s %s #%d · %s · 宿主判断 %s · 请求 %d · 工具 %d\n", status, r.Case, r.Number, r.Stop, r.Verdict, r.Calls, r.Tools)
			if len(r.Issues) > 0 {
				fmt.Fprintln(&b, "  ", strings.Join(r.Issues, ", "))
			}
			if e.Planned == 1 {
				for i, batch := range r.Rounds {
					fmt.Fprintf(&b, "  第 %d 轮  %s\n", i+1, strings.Join(batch, " + "))
				}
				for _, st := range r.Statements {
					fmt.Fprintf(&b, "  %s [%s] %s\n", st.Kind, strings.Join(st.EvidenceIDs, ","), st.Text)
				}
				for _, next := range r.Next {
					fmt.Fprintln(&b, "  下一步", next)
				}
			}
		}
	}
	if len(e.Sides) == 2 && e.Complete {
		fmt.Fprintf(&b, "\n逐题结果差异 %d %s\n", len(e.Differences), strings.Join(e.Differences, ", "))
	}
	if len(e.Controls) > 0 {
		ok := 0
		for _, c := range e.Controls {
			if c.Passed {
				ok++
			} else {
				fmt.Fprintln(&b, "FAIL", c.Case, c.Stop)
			}
		}
		fmt.Fprintf(&b, "独立的本地故障对照 %d/%d，不计入模型成绩\n", ok, len(e.Controls))
	}
	_, err := io.WriteString(out, b.String())
	return err
}
