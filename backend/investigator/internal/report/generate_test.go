package report_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/report"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

func TestGenerateReservesOneCallAndNeverRetries(t *testing.T) {
	w := inv.Workflow{Source: source.DemoIncident("counter"), Model: inv.OfflinePlanner{}, ModelName: "offline"}
	run, err := w.Run(t.Context(), ops.Target{Environment: "demo", App: "shop"}, inv.Login, inv.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"valid", "shape", "truncated", "timeout", "no_budget", "cancel", "wrong_scope", "wrong_goal", "old_ledger", "interrupted", "tool"} {
		t.Run(mode, func(t *testing.T) {
			local := run
			limit := inv.Limits{}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			reply := agent.CompletionResponse{FinishReason: agent.FinishReasonStop, Message: agent.Message{Role: agent.RoleAssistant, Content: valid}}
			calls := 1
			switch mode {
			case "shape":
				reply.Message.Content = "{}"
			case "truncated":
				reply.FinishReason = agent.FinishReasonLength
			case "tool":
				reply.Message.ToolCalls = []agent.ToolCall{{Name: "restart"}}
			case "no_budget":
				limit.MaxTurns = 3
				calls = 0
			case "cancel":
				cancel()
				calls = 0
			case "wrong_scope":
				local.Scope.Target = "demo/blog"
				calls = 0
			case "wrong_goal":
				local.Goal = inv.Backup
				calls = 0
			case "old_ledger":
				local.Evidence = ledger(t, "counter")
				calls = 0
			case "interrupted":
				local.StopReason = "deadline"
				calls = 0
			}
			script := fake.Reply(reply)
			if mode == "timeout" {
				script = fake.Fail(context.DeadlineExceeded)
			}
			provider := fake.New(script, fake.Fail(errors.New("extra call")))
			r, err := report.Generate(ctx, local, inv.Endpoint{Name: "offline", Provider: provider}, limit)
			if (err == nil) != (mode == "valid") || r.Usage == nil || r.Usage.ModelCalls != 3+calls || r.Usage.ToolCalls != 5 || provider.Remaining() != 2-calls {
				t.Fatalf("%v %+v", err, r)
			}
			if mode == "cancel" && (r.Status != "cancelled" || !errors.Is(err, context.Canceled)) {
				t.Fatal(r, err)
			}
			if calls > 0 {
				req := provider.Requests()[0]
				if len(req.Tools) != 0 || len(req.Messages) != 2 || !strings.Contains(req.Messages[0].Content, report.Schema()) || !strings.Contains(req.Messages[1].Content, "E005") || strings.Contains(req.Messages[1].Content, "api-01") {
					t.Fatal(req)
				}
			}
			if mode == "wrong_scope" || mode == "wrong_goal" || mode == "old_ledger" {
				if len(r.Evidence) != 0 || r.Status != "failed" {
					t.Fatal(r)
				}
			} else if mode != "cancel" && mode != "valid" && (r.Status != "partial" || len(r.Evidence) != 5 || len(r.Confirmed) != 0) {
				t.Fatal(r)
			}
		})
	}
}
