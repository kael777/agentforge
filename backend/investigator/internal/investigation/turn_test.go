package investigation

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
	"github.com/kael777/agentforge/backend/investigator/internal/tools"
)

type sample struct{ reads int }

func (*sample) Definition() agent.ToolDefinition {
	return agent.ToolDefinition{Name: "http_overview", Description: "读示例", InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)}
}
func (s *sample) Execute(context.Context, json.RawMessage) (string, error) {
	s.reads++
	return `{"requests":200,"errors_5xx":5}`, nil
}

func setup(t *testing.T) (agent.CompletionRequest, agent.CompletionResponse, *sample, *tools.Registry) {
	t.Helper()
	s := &sample{}
	r, err := tools.NewRegistry(s)
	if err != nil {
		t.Fatal(err)
	}
	req := agent.CompletionRequest{Model: "fake", Messages: []agent.Message{{Role: agent.RoleUser, Content: "有 5xx 吗？"}}, MaxOutputTokens: 128}
	ask := agent.CompletionResponse{Message: agent.Message{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{{ID: "c1", Name: "http_overview", Arguments: json.RawMessage("{}")}}}, FinishReason: agent.FinishReasonToolCalls}
	return req, ask, s, r
}

func TestToolRoundTrip(t *testing.T) {
	req, ask, s, r := setup(t)
	final := agent.CompletionResponse{Message: agent.Message{Role: agent.RoleAssistant, Content: "5/200 [E001]"}, FinishReason: agent.FinishReasonStop}
	model := fake.New(fake.Reply(ask), fake.Reply(final), fake.Reply(ask))
	got, err := RoundTrip(t.Context(), model, r, req)
	if err != nil || !reflect.DeepEqual(got, final) || s.reads != 1 || model.Remaining() != 1 {
		t.Fatalf("got=%+v reads=%d err=%v", got, s.reads, err)
	}
	calls := model.Requests()
	if len(calls) != 2 || len(calls[0].Tools) != 1 || len(calls[0].Messages) != 1 || len(calls[1].Messages) != 3 || len(calls[1].Tools) != 0 {
		t.Fatalf("意外的轮次或工具范围 %+v", calls)
	}
	msgs := calls[1].Messages
	if !reflect.DeepEqual(msgs[0], req.Messages[0]) || !reflect.DeepEqual(msgs[1], ask.Message) || msgs[2].Role != agent.RoleTool {
		t.Fatalf("历史错误 %+v", msgs)
	}
	result := msgs[2].ToolResult
	if result == nil || result.ToolCallID != "c1" || result.Name != "http_overview" || result.IsError {
		t.Fatalf("结果错误 %+v", result)
	}
	var evidence struct {
		ID   string `json:"evidence_id"`
		Data struct {
			Requests int
			Errors   int `json:"errors_5xx"`
		}
	}
	if json.Unmarshal([]byte(result.Content), &evidence) != nil || evidence.ID != "E001" || evidence.Data.Requests != 200 || evidence.Data.Errors != 5 {
		t.Fatal(result.Content)
	}
}

type badID struct{ *tools.Registry }

func (r badID) Execute(ctx context.Context, c agent.ToolCall) (agent.ToolResult, error) {
	result, err := r.Registry.Execute(ctx, c)
	result.ToolCallID = "c2"
	return result, err
}
func TestWrongCallID(t *testing.T) {
	req, ask, _, r := setup(t)
	m := fake.New(fake.Reply(ask), fake.Reply(ask))
	if _, err := RoundTrip(t.Context(), m, badID{r}, req); err == nil || len(m.Requests()) != 1 {
		t.Fatal("同名但 ID 不同，不能发出第二轮")
	}
}

func TestRoundTripStops(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*agent.CompletionResponse)
	}{
		{"multiple", func(r *agent.CompletionResponse) {
			r.Message.ToolCalls = append(r.Message.ToolCalls, agent.ToolCall{ID: "c2"})
		}},
		{"length", func(r *agent.CompletionResponse) { r.FinishReason = agent.FinishReasonLength }},
		{"unknown", func(r *agent.CompletionResponse) { r.Message.ToolCalls[0].Name = "shell" }},
		{"malformed", func(r *agent.CompletionResponse) { r.Message.ToolCalls[0].Arguments = json.RawMessage("null") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, ask, s, r := setup(t)
			tc.change(&ask)
			m := fake.New(fake.Reply(ask), fake.Reply(ask))
			if _, err := RoundTrip(t.Context(), m, r, req); err == nil || len(m.Requests()) != 1 || s.reads != 0 {
				t.Fatal("应在执行前拒绝")
			}
		})
	}
	req, ask, s, r := setup(t)
	m := fake.New(fake.Reply(ask), fake.Reply(ask), fake.Reply(ask))
	if _, err := RoundTrip(t.Context(), m, r, req); err == nil || len(m.Requests()) != 2 || s.reads != 1 {
		t.Fatal("第二次申请不得继续执行")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := RoundTrip(ctx, m, r, req); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
