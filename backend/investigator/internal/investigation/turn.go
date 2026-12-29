// Package investigation 演示一次工具往返。L2 固定两次模型请求，最多执行一次工具。
package investigation

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
)

type Registry interface {
	Definitions() []agent.ToolDefinition
	Execute(context.Context, agent.ToolCall) (agent.ToolResult, error)
}

// AppendResult 同时追加申请和结果，不能只发一条没有来源的 tool 消息。
func AppendResult(history []agent.Message, assistant agent.Message, result agent.ToolResult) ([]agent.Message, error) {
	if !assistant.MatchesToolResult(result) {
		return nil, errors.New("tool call and result do not match")
	}
	reply := agent.Message{Role: agent.RoleTool, ToolResult: &result}
	return append(slices.Clone(history), assistant, reply), nil
}

// RoundTrip 只接受教学场景的单个工具申请。任一步失败都不自动重试。
func RoundTrip(ctx context.Context, model agent.LLMProvider, registry Registry, req agent.CompletionRequest) (agent.CompletionResponse, error) {
	var empty agent.CompletionResponse
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	// 1. 由本次运行的注册表决定模型可见的工具。
	req.Tools = registry.Definitions()
	first, err := model.Complete(ctx, req)
	if err != nil {
		return empty, err
	}
	msg := first.Message
	if first.FinishReason != agent.FinishReasonToolCalls || msg.Role != agent.RoleAssistant || len(msg.ToolCalls) != 1 || msg.ToolResult != nil {
		return empty, errors.New("L2 expects exactly one tool request")
	}

	// 2. 工具执行权在宿主。只有成功的 JSON 结果才作为本次调查的第一份证据。
	result, err := registry.Execute(ctx, msg.ToolCalls[0])
	if err != nil {
		return empty, err
	}
	if result.IsError || !msg.MatchesToolResult(result) || !json.Valid([]byte(result.Content)) {
		return empty, errors.New("invalid tool result")
	}
	evidence, err := json.Marshal(struct {
		ID   string          `json:"evidence_id"`
		Data json.RawMessage `json:"data"`
	}{"E001", json.RawMessage(result.Content)})
	if err != nil {
		return empty, err
	}
	result.Content = string(evidence)

	// 3. 保留模型原来的申请。第二次只收尾，不再向模型提供工具。
	req.Messages, err = AppendResult(req.Messages, msg, result)
	if err != nil {
		return empty, err
	}
	req.Tools = nil
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	final, err := model.Complete(ctx, req)
	if err != nil {
		return empty, err
	}
	if final.FinishReason != agent.FinishReasonStop || final.Message.Role != agent.RoleAssistant ||
		len(final.Message.ToolCalls) != 0 || final.Message.ToolResult != nil || strings.TrimSpace(final.Message.Content) == "" {
		return empty, errors.New("L2 expects a final text answer")
	}
	return final, nil
}
