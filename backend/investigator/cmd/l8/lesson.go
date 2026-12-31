package main

import (
	"context"
	"io"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/adkrun"
	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
	"github.com/kael777/agentforge/backend/investigator/internal/approval/exercise"
	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/report"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
	"github.com/kael777/agentforge/backend/investigator/internal/telemetry"
)

type delayedPool struct{ source.Incident }

func (s delayedPool) Pool(ctx context.Context, _ ops.Scope) (ops.Pool, error) {
	// 只让本地连接池样本的读取超时，其他并行探针继续。
	ctx, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	<-ctx.Done()
	return ops.Pool{}, ctx.Err()
}

func lesson(ctx context.Context, scene, review string, in io.Reader, terminal io.Writer) string {
	target := ops.Target{Environment: "demo", App: "shop"}
	if scene == "retry" {
		return retry(ctx, target)
	}
	data := scene
	if scene == "cycle" || scene == "tool-timeout" || scene == "unknown" {
		data = "counter"
	}
	settings := inv.LabRouting(false, scene == "cycle")
	settings.Fast.Provider = fake.WithUsage(settings.Fast.Provider, 100, 20)
	settings.Reasoning.Provider = fake.WithUsage(settings.Reasoning.Provider, 300, 60)
	src := source.DemoIncident(data)
	w := inv.Workflow{Source: src, Routing: settings, Specialists: adkrun.Specialists{}}
	if scene == "tool-timeout" {
		w.Source = delayedPool{src}
	}
	goal := inv.Login
	if scene == "backup" {
		goal = inv.Backup
	}
	run, err := w.Run(ctx, target, goal, inv.Limits{})
	if err != nil {
		return run.StopReason
	}
	var writer agent.LLMProvider = report.OfflineWriter{}
	if scene != "unknown" {
		writer = fake.WithUsage(writer, 200, 40)
	}
	result, err := report.Generate(ctx, run, inv.Endpoint{Name: "lab-writer", Provider: writer}, inv.Limits{})
	if err != nil {
		return result.StopReason
	}
	// 独立、显式开启的 L7 练习。调查结论不自动转成重启申请。
	if review != "" {
		decision := exercise.Run(ctx, review, in, terminal)
		if decision != "dry_run_only" {
			return decision
		}
	}
	return "stop"
}

// 让 L3 自己决定是否重试。即使超时，第一次已报告的用量也要保留。
func retry(ctx context.Context, target ops.Target) string {
	src := source.DemoIncident("counter")
	scope, err := src.Bind(ctx, target, 15*time.Minute)
	if err != nil {
		return telemetry.Outcome(err)
	}
	first := agent.CompletionResponse{UsageKnown: true, Usage: agent.TokenUsage{InputTokens: 400, OutputTokens: 100, TotalTokens: 500}}
	second := agent.CompletionResponse{UsageKnown: true, Usage: agent.TokenUsage{InputTokens: 800, OutputTokens: 200, TotalTokens: 1000},
		FinishReason: agent.FinishReasonStop, Message: agent.Message{Role: agent.RoleAssistant, Content: "演示结束"}}
	model := fake.New(fake.ScriptedResult{Response: first, Err: context.DeadlineExceeded}, fake.Reply(second))
	runner := inv.Runner{Model: model, ModelName: "lab-fast", Reader: src}
	r, _ := runner.Run(ctx, inv.Request{Question: "演示一次超时重试", Scope: scope, Limits: inv.Limits{MaxModelRetries: 1}})
	return r.StopReason
}
