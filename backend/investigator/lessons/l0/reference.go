package l0

import (
	"context"
	"encoding/json"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
)

// Reference 只发起一轮请求。工具的声明描述了能力，执行要由宿主另行安排。
func Reference(ctx context.Context, model agent.LLMProvider, question string) (agent.CompletionResponse, error) {
	request := agent.CompletionRequest{
		Model: "fake",
		Messages: []agent.Message{
			{Role: agent.RoleUser, Content: question},
		},
		Tools: []agent.ToolDefinition{{
			Name:        "scrape_status",
			Description: "查看近期监控采样是否完整",
			InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
		}},
	}

	return model.Complete(ctx, request)
}
