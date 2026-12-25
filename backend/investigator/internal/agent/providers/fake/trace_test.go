package fake_test

import (
	"encoding/json"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
)

func TestOneTurnOnly(t *testing.T) {
	reply := agent.CompletionResponse{
		Message: agent.Message{
			Role: agent.RoleAssistant,
			ToolCalls: []agent.ToolCall{{
				ID: "c1", Name: "scrape_status", Arguments: json.RawMessage(`{}`),
			}},
		},
		FinishReason: agent.FinishReasonToolCalls,
	}
	// 预置两轮回复，观察第一次 Complete 会消费多少条。
	p := fake.New(fake.Reply(reply), fake.Reply(agent.CompletionResponse{
		Message:      agent.Message{Role: agent.RoleAssistant, Content: "采样信息不足。"},
		FinishReason: agent.FinishReasonStop,
	}))
	got, err := p.Complete(t.Context(), agent.CompletionRequest{
		Model:    "fake",
		Messages: []agent.Message{{Role: agent.RoleUser, Content: "最近五分钟登录接口恢复了吗？"}},
		Tools: []agent.ToolDefinition{{
			Name: "scrape_status", Description: "查看采样覆盖",
			InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	requests := p.Requests()
	if len(requests) != 1 || p.Remaining() != 1 {
		t.Fatalf("请求 %d 次，剩余 %d 条回复，期望各为 1", len(requests), p.Remaining())
	}
	if history := requests[0].Messages; len(history) != 1 || history[0].Role != agent.RoleUser || history[0].ToolResult != nil {
		t.Fatalf("第一轮只应包含用户消息，实际为 %+v", history)
	}
	if got.FinishReason != agent.FinishReasonToolCalls || len(got.Message.ToolCalls) != 1 || got.Message.ToolCalls[0].ID != "c1" || got.Message.ToolResult != nil {
		t.Fatalf("期望一条工具请求，实际为 %+v", got)
	}
}
