package chat

import (
	"encoding/json"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
)

func TestToolMessagesOnWire(t *testing.T) {
	for _, vendor := range []Vendor{OpenAI, DeepSeek} {
		t.Run(string(vendor), func(t *testing.T) {
			var count atomic.Int32
			model := local(t, vendor, func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				var body struct {
					Messages []struct {
						Role, Content string
						ID            string `json:"tool_call_id"`
						Calls         []struct {
							ID, Type string
							Function struct{ Name, Arguments string }
						} `json:"tool_calls"`
					}
				}
				if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Messages) != 4 {
					t.Error("expected four messages")
					return
				}
				a, b := body.Messages[2], body.Messages[3]
				if a.Role != "assistant" || len(a.Calls) != 1 || a.Calls[0].Type != "function" || a.Calls[0].Function.Name != "http_overview" || a.Calls[0].Function.Arguments != "{}" || a.Calls[0].ID != "c1" || b.Role != "tool" || b.ID != "c1" || b.Content != `{"requests":200}` {
					t.Errorf("bad pair %+v %+v", a, b)
				}
				reply(w, 200, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"已收到"}}]}`)
			})
			req := question()
			if vendor == OpenAI {
				req.Model = "openai-test-model"
			}
			req.Tools = nil
			req.Messages = append(req.Messages,
				agent.Message{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{{ID: "c1", Name: "http_overview", Arguments: json.RawMessage("{}")}}},
				agent.Message{Role: agent.RoleTool, ToolResult: &agent.ToolResult{ToolCallID: "c1", Name: "http_overview", Content: `{"requests":200}`}})
			got, err := model.Complete(t.Context(), req)
			if err != nil || got.Message.Content != "已收到" {
				t.Fatal(err)
			}
			req.Messages[3].ToolResult.ToolCallID = "different"
			if _, err := model.Complete(t.Context(), req); !errors.Is(err, ErrInvalidRequest) || count.Load() != 1 {
				t.Fatal("错误配对发出了 HTTP 请求")
			}
		})
	}
}
