package main

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/telemetry"
)

func render(out io.Writer, v telemetry.View) error {
	var text strings.Builder
	fmt.Fprintf(&text, "Trace %s · 本地模拟用量与单价\n", v.TraceID)
	children := map[string][]telemetry.Span{}
	var slow telemetry.Span
	for _, s := range v.Spans {
		children[s.ParentID] = append(children[s.ParentID], s)
		if s.Op == "tool" && (slow.ID == "" || s.DurationNS > slow.DurationNS) {
			slow = s
		}
	}
	var printTree func(string, string)
	printTree = func(parent, indent string) {
		for _, s := range children[parent] {
			fmt.Fprintf(&text, "%s%s", indent, s.Op)
			if s.Name != "" {
				fmt.Fprintf(&text, " %s", s.Name)
			}
			if s.Hop != "" {
				if s.LinkedPlan != "" {
					text.WriteString(" ←")
				}
				fmt.Fprintf(&text, " %s", s.Hop)
			}
			fmt.Fprintf(&text, " · %s · %s", time.Duration(s.DurationNS), s.Outcome)
			if s.Retry {
				text.WriteString(" · retry")
			}
			if s.Op == "model" {
				switch {
				case s.Usage == nil:
					text.WriteString(" · 用量未知")
				case s.Usage.Total != s.Usage.Input+s.Usage.Output:
					fmt.Fprintf(&text, " · %d tokens，未拆分", s.Usage.Total)
				default:
					fmt.Fprintf(&text, " · in=%d out=%d", s.Usage.Input, s.Usage.Output)
				}
			}
			text.WriteByte('\n')
			printTree(s.ID, indent+"  ")
		}
	}
	printTree("", "")
	if slow.ID != "" {
		fmt.Fprintf(&text, "耗时最长的工具 %s · %s · %s\n", slow.Name, time.Duration(slow.DurationNS), slow.Outcome)
	}
	fmt.Fprintln(&text, "\n模型用量（请求数包含重试）")
	line := func(name string, t telemetry.Totals) {
		kind := "模拟估算"
		if !t.Complete {
			kind = "已知小计，费用不完整"
		}
		fmt.Fprintf(&text, "%-14s %d 次 · 失败 %d · 重试 %d · 已知 %d tokens · %s $%d.%06d · 缺用量 %d · 未计价 %d\n", name, t.Attempts, t.Failures, t.Retries, t.Tokens, kind, t.MicroUSD/1_000_000, t.MicroUSD%1_000_000, t.MissingUsage, t.Unpriced)
	}
	for _, model := range slices.Sorted(maps.Keys(v.ByModel)) {
		line(model, v.ByModel[model])
	}
	line("合计", v.Totals)
	_, err := io.WriteString(out, text.String())
	return err
}
