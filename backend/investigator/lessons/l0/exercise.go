package l0

import (
	"context"
	"encoding/json"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
)

// YourTurn 是你的 L0 练习。只改这个函数，完成后移除未使用的 errors 导入。
func YourTurn(ctx context.Context, model agent.LLMProvider, question string) (agent.CompletionResponse, error) {
	var req agent.CompletionRequest
	req.Messages = []agent.Message{{Role: agent.RoleUser, Content: question}}
	req.Model = "fake"
	// TODO 2. 声明无参数工具 http_overview，输入必须是空对象。
	var tool agent.ToolDefinition
	tool.Name = "http_overview"
	tool.Description = "查看当前服务在指定时间段内的 HTTP 请求总数和错误数"
	tool.InputSchema = json.RawMessage(`{
		"type": "object",
		"properties": {},
		"additionalProperties": false
	}`)
	req.Tools = []agent.ToolDefinition{tool}
	// TODO 3. 用传入的 ctx 和 model 完成一轮，原样返回响应和错误。
	return model.Complete(ctx, req)
}
