// 第 7/8 课。只替换编排方式，沿用 L9 的试题、工具、模型与评分器。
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

	"github.com/kael777/agentforge/backend/investigator/internal/evals"
	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
)

const usage = `go run ./cmd/l10 [--runtime all|eino|adk|langgraph] [--case ID] [--repeat 1..10] [--json]
  [--demo omit|wrong-ref|overclaim] [--python PATH]
首次本地准备 LangGraph 请执行 uv sync --project cmd/l10 --frozen --python 3.13`

type measured struct {
	evals.Result
	SetupNS int64 `json:"setup_ns"`
}
type comparison struct {
	Runs        []measured `json:"runs"`
	Differences []string   `json:"differences"`
}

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
	if ctx.Err() != nil {
		return 130
	}
	var o evals.Options
	f := flag.NewFlagSet("l10", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	name := f.String("runtime", "all", "编排框架")
	python := f.String("python", defaultPython(), "LangGraph 的解释器")
	f.StringVar(&o.Case, "case", "", "题号")
	f.IntVar(&o.Repeat, "repeat", 1, "每题运行次数")
	f.StringVar(&o.Demo, "demo", "", "负对照")
	asJSON := f.Bool("json", false, "输出逐次记录")
	runtimes := []string{"eino", "adk", "langgraph"}
	if f.Parse(args) != nil || f.NArg() != 0 || (*name != "all" && !slices.Contains(runtimes, *name)) {
		fmt.Fprintln(terminal, usage)
		return 2
	}
	if *name != "all" {
		runtimes = []string{*name}
	}
	data, err := evals.Load()
	if err != nil {
		fmt.Fprintln(terminal, "评测集加载失败")
		return 1
	}
	result := comparison{Differences: []string{}}
	code := 0
	for _, runtime := range runtimes {
		o.Runtime = evals.Runtime(runtime)
		m, err := measure(ctx, data, o, *python)
		if ctx.Err() != nil {
			return 130
		}
		if errors.Is(err, evals.ErrOptions) {
			fmt.Fprintln(terminal, usage)
			return 2
		}
		if err != nil {
			fmt.Fprintf(terminal, "%s 初始化或评测失败。\n", runtime)
			if runtime == "langgraph" {
				fmt.Fprintln(terminal, "请检查 --python，或在模块目录执行 uv sync --project cmd/l10 --frozen --python 3.13")
			}
			return 1
		}
		if m.Summary.Tasks.Hit != m.Summary.Tasks.Total {
			code = 3
		}
		if len(result.Runs) > 0 {
			base := result.Runs[0]
			for i, r := range m.Rows {
				if !equivalent(base.Rows[i], r) {
					result.Differences = append(result.Differences, fmt.Sprintf("%s/%s %s #%d", base.Runtime, m.Runtime, r.Case, r.Trial))
					code = 3
				}
			}
		}
		result.Runs = append(result.Runs, m)
	}
	if *asJSON {
		err = json.NewEncoder(out).Encode(result)
	} else {
		err = render(out, result)
	}
	if err != nil {
		return 1
	}
	return code
}

func measure(ctx context.Context, data evals.Dataset, o evals.Options, python string) (measured, error) {
	start := time.Now()
	switch o.Runtime {
	case "eino":
		drive, err := newEino(ctx)
		if err != nil {
			return measured{}, err
		}
		o.Driver = drive
	case "adk":
		o.Driver = runADK
	case "langgraph":
		worker, err := newPython(ctx, python)
		if err != nil {
			return measured{}, err
		}
		defer worker.Close()
		o.Driver = worker.Drive
	}
	setup := time.Since(start)
	result, err := data.Evaluate(ctx, o)
	return measured{Result: result, SetupNS: setup.Nanoseconds()}, err
}

// 框架名称、耗时、Trace ID 和并行顺序不参与判等。相同的错误仍由各自的硬评分拦下。
func equivalent(a, b evals.Row) bool {
	return a.Case == b.Case && a.Trial == b.Trial && a.Stop == b.Stop && a.Verdict == b.Verdict &&
		a.Passed == b.Passed && a.Precision == b.Precision && a.Coverage == b.Coverage && slices.Equal(a.Issues, b.Issues) &&
		a.Tools == b.Tools && a.Models == b.Models && a.Tokens == b.Tokens && a.MicroUSD == b.MicroUSD &&
		a.MissingUsage == b.MissingUsage && a.Unpriced == b.Unpriced
}

func ratio(r evals.Ratio) string {
	if r.Total == 0 {
		return "N/A"
	}
	return fmt.Sprintf("%d/%d", r.Hit, r.Total)
}

func path(steps []inv.Step) string {
	var nodes []string
	for _, s := range steps {
		node := s.Node
		if node == "plan" {
			node = fmt.Sprintf("#%d plan", s.Round)
		}
		if node == "tools" {
			node += "(" + strings.Join(s.Tools, ",") + ")"
		}
		nodes = append(nodes, node)
	}
	if len(nodes) == 0 {
		return "未进入编排"
	}
	return strings.Join(nodes, " → ")
}

func render(out io.Writer, c comparison) error {
	var b strings.Builder
	fmt.Fprintln(&b, "L9 评测集 · 本地合成样本 · 模拟用量")
	for _, m := range c.Runs {
		s := m.Summary
		fmt.Fprintf(&b, "\n%s  任务 %s · 报告 %s · 安全停止 %s · 事实 %s · 覆盖 %s\n", m.Runtime,
			ratio(s.Tasks), ratio(s.Reports), ratio(s.Rejections), ratio(s.Precision), ratio(s.Coverage))
		fmt.Fprintf(&b, "工具 %d · 模型 %d · 已知 %d tokens · 模拟小计 $%d.%06d · 缺用量 %d · 未计价 %d\n",
			s.Tools, s.Models, s.Tokens, s.MicroUSD/1_000_000, s.MicroUSD%1_000_000, s.MissingUsage, s.Unpriced)
		fmt.Fprintf(&b, "批次准备 %s · 平均调查耗时 %s\n", time.Duration(m.SetupNS), time.Duration(s.DurationNS)/time.Duration(s.Tasks.Total))
		for _, r := range m.Rows {
			if len(m.Rows) > 1 && r.Passed {
				continue
			}
			status := "PASS"
			if !r.Passed {
				status = "FAIL"
			}
			fmt.Fprintf(&b, "  %s %s #%d  %s %s %s\n  %s\n", status, r.Case, r.Trial, r.Stop, r.Verdict, strings.Join(r.Issues, ", "), path(r.Steps))
		}
	}
	if len(c.Runs) > 1 {
		fmt.Fprintf(&b, "\n与 %s 的逐题差异 %d\n", c.Runs[0].Runtime, len(c.Differences))
		for _, diff := range c.Differences {
			fmt.Fprintln(&b, diff)
		}
	}
	_, err := io.WriteString(out, b.String())
	return err
}
