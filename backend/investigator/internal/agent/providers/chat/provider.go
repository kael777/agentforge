package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
)

type Provider struct {
	jsonMode bool
	vendor   Vendor
	service  openai.ChatCompletionService
}

var _ agent.LLMProvider = (*Provider)(nil)

var (
	ErrRateLimited     = errors.New("chat: rate limited (HTTP 429)")
	ErrInvalidRequest  = errors.New("chat: invalid request or tool history")
	ErrInvalidResponse = errors.New("chat: invalid or empty response")
)

// JSONMode 返回独立的客户端配置。结构和证据仍须由宿主逐项复核。
func (p Provider) JSONMode() *Provider {
	p.jsonMode = true
	return &p
}

// Complete 只做一次非流式请求。工具申请作为数据返回，是否执行由宿主决定。
func (p *Provider) Complete(ctx context.Context, req agent.CompletionRequest) (agent.CompletionResponse, error) {
	if err := ctx.Err(); err != nil {
		return agent.CompletionResponse{}, err
	}
	params, err := requestParams(req)
	if err != nil {
		return agent.CompletionResponse{}, err
	}
	var opts []option.RequestOption
	if p.jsonMode {
		opts = append(opts, option.WithJSONSet("response_format.type", "json_object"))
	}
	limit := openai.Int(int64(req.MaxOutputTokens))
	if p.vendor == DeepSeek {
		params.MaxTokens = limit
		opts = append(opts, option.WithJSONSet("thinking.type", "disabled"))
	} else {
		params.MaxCompletionTokens = limit
	}

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	raw, err := p.service.New(ctx, params, opts...)
	if err != nil {
		// SDK 错误可能包含请求和原始响应。调用者只获得安全的错误类型或状态码。
		if ctx.Err() != nil {
			return agent.CompletionResponse{}, ctx.Err()
		}
		var apiErr *openai.Error
		if errors.As(err, &apiErr) {
			if apiErr.StatusCode == http.StatusTooManyRequests {
				return agent.CompletionResponse{}, ErrRateLimited
			}
			return agent.CompletionResponse{}, fmt.Errorf("chat: HTTP %d", apiErr.StatusCode)
		}
		return agent.CompletionResponse{}, errors.New("chat: request failed")
	}
	return response(raw)
}

func requestParams(req agent.CompletionRequest) (openai.ChatCompletionNewParams, error) {
	params := openai.ChatCompletionNewParams{Model: req.Model}
	if strings.TrimSpace(req.Model) == "" || req.MaxOutputTokens <= 0 || len(req.Messages) == 0 {
		return params, ErrInvalidRequest
	}
	for i := 0; i < len(req.Messages); i++ {
		m := req.Messages[i]
		if m.Role == agent.RoleAssistant {
			if i+1 >= len(req.Messages) {
				return params, ErrInvalidRequest
			}
			next := req.Messages[i+1]
			// 多轮历史里的文本回答必须有对应的上一问和下一次追问。
			if len(m.ToolCalls) == 0 && m.ToolResult == nil && strings.TrimSpace(m.Content) != "" &&
				i > 0 && req.Messages[i-1].Role == agent.RoleUser && next.Role == agent.RoleUser {
				params.Messages = append(params.Messages, openai.AssistantMessage(m.Content))
				continue
			}
			// 工具申请仍然只接受紧邻且正确配对的 assistant + tool。
			if next.Role != agent.RoleTool || next.ToolResult == nil || next.Content != "" || len(next.ToolCalls) != 0 || !m.MatchesToolResult(*next.ToolResult) {
				return params, ErrInvalidRequest
			}
			call := m.ToolCalls[0]
			if !json.Valid(call.Arguments) {
				return params, ErrInvalidRequest
			}
			assistant := openai.AssistantMessage(m.Content)
			assistant.OfAssistant.ToolCalls = []openai.ChatCompletionMessageToolCallUnionParam{{
				OfFunction: &openai.ChatCompletionMessageFunctionToolCallParam{
					ID: call.ID,
					Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{
						Name: call.Name, Arguments: string(call.Arguments),
					},
				},
			}}
			reply := openai.ToolMessage(next.ToolResult.Content, next.ToolResult.ToolCallID)
			params.Messages = append(params.Messages, assistant, reply)
			i++
			continue
		}
		if strings.TrimSpace(m.Content) == "" || len(m.ToolCalls) > 0 || m.ToolResult != nil {
			return params, ErrInvalidRequest
		}
		switch m.Role {
		case agent.RoleSystem:
			params.Messages = append(params.Messages, openai.SystemMessage(m.Content))
		case agent.RoleUser:
			params.Messages = append(params.Messages, openai.UserMessage(m.Content))
		default:
			return params, ErrInvalidRequest
		}
	}
	for _, tool := range req.Tools {
		var schema openai.FunctionParameters
		if tool.Name == "" || json.Unmarshal(tool.InputSchema, &schema) != nil || schema["type"] != "object" {
			return params, ErrInvalidRequest
		}
		params.Tools = append(params.Tools, openai.ChatCompletionFunctionTool(openai.FunctionDefinitionParam{
			Name: tool.Name, Description: openai.String(tool.Description), Parameters: schema,
		}))
	}
	return params, nil
}

// response 只提取项目需要的白名单字段，不记录原始响应和推理内容。
func response(raw *openai.ChatCompletion) (agent.CompletionResponse, error) {
	var out agent.CompletionResponse
	if raw == nil || len(raw.Choices) != 1 {
		return out, ErrInvalidResponse
	}
	u := raw.Usage
	if u.JSON.PromptTokens.Valid() && u.JSON.CompletionTokens.Valid() && u.JSON.TotalTokens.Valid() {
		out.UsageKnown = true
		out.Usage = agent.TokenUsage{InputTokens: int(u.PromptTokens), OutputTokens: int(u.CompletionTokens), TotalTokens: int(u.TotalTokens)}
	}
	choice := raw.Choices[0]
	msg := choice.Message
	if msg.Role != "assistant" {
		return out, ErrInvalidResponse
	}
	finish := agent.FinishReason(choice.FinishReason)
	switch finish {
	case agent.FinishReasonStop:
		if strings.TrimSpace(msg.Content) == "" || len(msg.ToolCalls) > 0 {
			return out, ErrInvalidResponse
		}
	case agent.FinishReasonToolCalls:
		if len(msg.ToolCalls) == 0 {
			return out, ErrInvalidResponse
		}
	case agent.FinishReasonLength:
		// 被截断的参数绝不能当作完整调用。
		if len(msg.ToolCalls) > 0 {
			return out, ErrInvalidResponse
		}
	default:
		return out, ErrInvalidResponse
	}

	result := agent.Message{Role: agent.RoleAssistant, Content: msg.Content}
	for _, call := range msg.ToolCalls {
		args := json.RawMessage(call.Function.Arguments)
		if call.Type != "function" || call.ID == "" || call.Function.Name == "" || !json.Valid(args) {
			return out, ErrInvalidResponse
		}
		result.ToolCalls = append(result.ToolCalls, agent.ToolCall{ID: call.ID, Name: call.Function.Name, Arguments: args})
	}
	out.Message = result
	out.FinishReason = finish
	return out, nil
}
