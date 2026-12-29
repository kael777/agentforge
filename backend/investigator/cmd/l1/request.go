package main

import (
	"encoding/json"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
)

// request 是本课的练习入口。两次实验只改变是否声明工具。
func request(withTools bool) agent.CompletionRequest {
	req := agent.CompletionRequest{
		Model:           "deepseek-flash",
		MaxOutputTokens: 128,
		Messages: []agent.Message{
			{Role: agent.RoleSystem, Content: "你是只读运维助手。缺少证据时，优先申请可用工具。没有工具就说明缺少什么，不要编造数据。"},
			{Role: agent.RoleUser, Content: "示例应用 demo/shop 最近五分钟的 API 请求有 5xx 吗？"},
		},
	}
	if withTools {
		req.Tools = []agent.ToolDefinition{{
			Name:        "http_overview",
			Description: "查看当前应用最近五分钟的 HTTP 请求总数和 5xx 错误数",
			InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
		}}
	}
	return req
}
