package agent

import (
	"encoding/json"
	"slices"
)

// Role identifies the participant that produced a message.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// Message is the provider-neutral representation of one conversation turn.
// Assistant messages may contain tool calls, while tool messages contain one
// tool result.
type Message struct {
	Role       Role        `json:"role"`
	Content    string      `json:"content,omitempty"`
	ToolCalls  []ToolCall  `json:"tool_calls,omitempty"`
	ToolResult *ToolResult `json:"tool_result,omitempty"`
}

// Clone copies mutable tool arguments and results as well as the message itself.
func (m Message) Clone() Message {
	m.ToolCalls = slices.Clone(m.ToolCalls)
	for i := range m.ToolCalls {
		m.ToolCalls[i].Arguments = slices.Clone(m.ToolCalls[i].Arguments)
	}
	if m.ToolResult != nil {
		result := *m.ToolResult
		m.ToolResult = &result
	}
	return m
}

// ToolDefinition describes a tool that the model is allowed to request.
// InputSchema must contain a JSON Schema object.
type ToolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}

// ToolCall is a model request to execute a named tool with JSON arguments.
type ToolCall struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// ToolResult is the output returned to the model after a tool call.
type ToolResult struct {
	ToolCallID string `json:"tool_call_id"`
	Name       string `json:"name"`
	Content    string `json:"content"`
	IsError    bool   `json:"is_error,omitempty"`
}

// CompletionRequest contains the provider-neutral inputs for one model turn.
type CompletionRequest struct {
	Model           string           `json:"model"`
	Messages        []Message        `json:"messages"`
	Tools           []ToolDefinition `json:"tools,omitempty"`
	MaxOutputTokens int              `json:"max_output_tokens,omitempty"`
}

// FinishReason explains why a provider ended a model turn.
type FinishReason string

const (
	FinishReasonStop      FinishReason = "stop"
	FinishReasonToolCalls FinishReason = "tool_calls"
	FinishReasonLength    FinishReason = "length"
)

// TokenUsage reports provider token accounting when it is available.
type TokenUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	TotalTokens  int `json:"total_tokens"`
}

// Valid 兼容只提供总数的来源。缺失输入输出拆分时保留总数，不能按单价推算。
func (u TokenUsage) Valid() bool {
	return u.InputTokens >= 0 && u.OutputTokens >= 0 && u.TotalTokens >= 0 && u.TotalTokens <= 1_000_000_000 &&
		(u.InputTokens == 0 && u.OutputTokens == 0 || u.InputTokens <= u.TotalTokens && u.TotalTokens-u.InputTokens == u.OutputTokens)
}

// CompletionResponse is one provider response. A response either asks for
// tools through Message.ToolCalls or returns final text in Message.Content.
type CompletionResponse struct {
	Message      Message      `json:"message"`
	FinishReason FinishReason `json:"finish_reason"`
	Usage        TokenUsage   `json:"usage"`
	UsageKnown   bool         `json:"usage_known"` // 缺少用量时不能把零值当成实际消耗。
}
