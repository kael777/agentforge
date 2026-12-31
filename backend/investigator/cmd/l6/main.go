// 第 3/8 课。只使用本地合成数据和离线模型。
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

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/report"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

const usage = "go run ./cmd/l6 --schema 或 go run ./cmd/l6 [--case counter|pool|429|gap|idle|quiet|logs-down|backup] [--proposal auto|rising|forged|cause|stdin] [--json] demo/shop|demo/blog"

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdin, os.Stdout)
	cancel()
	os.Exit(code)
}

func run(ctx context.Context, args []string, in io.Reader, out io.Writer) int {
	if slices.Equal(args, []string{"--schema"}) {
		fmt.Fprint(out, report.Schema())
		return 0
	}
	if slices.Equal(args, []string{"--help"}) {
		fmt.Fprintln(out, usage)
		return 0
	}
	fs := flag.NewFlagSet("l6", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	scene := fs.String("case", "counter", "离线样本")
	mode := fs.String("proposal", "auto", "模拟模型回答")
	asJSON := fs.Bool("json", false, "输出报告 JSON")
	invalid := func() int { fmt.Fprintln(out, usage); return 2 }
	if fs.Parse(args) != nil || fs.NArg() != 1 || !slices.Contains([]string{"auto", "rising", "forged", "cause", "stdin"}, *mode) {
		return invalid()
	}
	target, err := ops.ParseTarget(fs.Arg(0))
	if err != nil || !(source.Fixture{}).Allows(target) {
		return invalid()
	}
	goal := inv.Login
	if *scene == "backup" {
		goal = inv.Backup
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	w := inv.Workflow{Source: source.DemoIncident(*scene), Model: inv.OfflinePlanner{}, ModelName: "offline"}
	run, err := w.Run(ctx, target, goal, inv.Limits{})
	if errors.Is(err, context.Canceled) {
		return 130
	}
	if err != nil {
		if run.StopReason == "scope_unavailable" {
			return invalid()
		}
		fmt.Fprintln(out, run.StopReason)
		return 1
	}
	// 课堂可替换一次模型的原始回答，所有样本都经过相同的请求预算与校验器。
	var provider agent.LLMProvider = report.OfflineWriter{}
	if *mode != "auto" {
		raw := examples[*mode]
		if *mode == "stdin" {
			b, err := io.ReadAll(io.LimitReader(in, report.MaxProposalBytes+1))
			if err != nil {
				return 1
			}
			raw = string(b)
		}
		provider = fake.New(fake.Reply(agent.CompletionResponse{FinishReason: agent.FinishReasonStop, Message: agent.Message{Role: agent.RoleAssistant, Content: raw}}))
	}
	r, err := report.Generate(ctx, run, inv.Endpoint{Name: "offline-writer", Provider: provider}, inv.Limits{})
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if enc.Encode(r) != nil {
			return 1
		}
	} else {
		fmt.Fprintf(out, "[%s] %s · %s · %s\n", r.Status, r.StopReason, r.Scope.Target, *mode)
		for _, e := range r.Evidence {
			fmt.Fprintf(out, "  %s  %-16s %s\n", e.ID, e.Tool, e.Summary)
		}
		for _, group := range []struct {
			title string
			items []report.Statement
		}{
			{"已确认", r.Confirmed}, {"假设", r.Hypotheses}, {"反证", r.Counterevidence}, {"已排除", r.RuledOut}, {"未检查", r.Unchecked},
		} {
			for _, item := range group.items {
				fmt.Fprintf(out, "[%s] %s %s\n", group.title, strings.Join(item.EvidenceIDs, ","), item.Text)
			}
		}
		for _, next := range r.NextChecks {
			fmt.Fprintln(out, "[下一步]", next)
		}
		if r.Status == "partial" {
			fmt.Fprintln(out, "[降级] 提案未通过，只展示已核验的读数。")
		}
	}
	switch {
	case errors.Is(err, context.Canceled):
		return 130
	case r.Status == "partial":
		return 3
	case err != nil:
		return 1
	default:
		return 0
	}
}
