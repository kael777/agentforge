package adkrun

import (
	"context"
	"encoding/json"
	"errors"
	"iter"

	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/investigation"
)

// bridge 每次只请求一轮。ADK 提供历史，AgentForge 在调用模型之前扣预算。
type bridge struct {
	name    string
	session *investigation.Session
}

func (b *bridge) Name() string                   { return b.name }
func (*bridge) Capabilities() model.Capabilities { return model.Capabilities{} }

func (b *bridge) GenerateContent(ctx context.Context, req *model.LLMRequest, stream bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		if stream {
			yield(nil, errors.New("L4 requires non-streaming mode"))
			return
		}
		history, err := messages(req.Contents)
		if err != nil {
			yield(nil, err)
			return
		}
		reply, err := b.session.Next(ctx, history)
		if err != nil {
			yield(nil, err)
			return
		}
		msg := reply.Message
		content := genai.NewContentFromText(msg.Content, genai.RoleModel)
		if reply.FinishReason == agent.FinishReasonToolCalls {
			// Next 已检查整轮只有一个申请，并在解码成 map 之前拒绝了重复键。
			call := msg.ToolCalls[0]
			var args map[string]any
			if err := json.Unmarshal(call.Arguments, &args); err != nil {
				yield(nil, err)
				return
			}
			content.Parts = []*genai.Part{{FunctionCall: &genai.FunctionCall{ID: call.ID, Name: call.Name, Args: args}}}
		}
		yield(&model.LLMResponse{Content: content}, nil)
	}
}

// 本课只处理单个用户问题和完整的申请/结果对。框架回传的工具结果按原 ID 配对。
func messages(contents []*genai.Content) ([]agent.Message, error) {
	var history []agent.Message
	for _, c := range contents {
		if c == nil || len(c.Parts) != 1 || c.Parts[0] == nil {
			return nil, errors.New("unexpected ADK content")
		}
		part := c.Parts[0]
		switch {
		case part.FunctionCall != nil:
			fc := part.FunctionCall
			args, err := json.Marshal(fc.Args)
			if err != nil {
				return nil, err
			}
			call := agent.ToolCall{ID: fc.ID, Name: fc.Name, Arguments: args}
			history = append(history, agent.Message{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{call}})
		case part.FunctionResponse != nil:
			fr := part.FunctionResponse
			body, _ := fr.Response["content"].(string)
			failed, _ := fr.Response["is_error"].(bool)
			result := agent.ToolResult{ToolCallID: fr.ID, Name: fr.Name, Content: body, IsError: failed}
			if len(history) == 0 || !history[len(history)-1].MatchesToolResult(result) {
				return nil, errors.New("unpaired ADK tool response")
			}
			history = append(history, agent.Message{Role: agent.RoleTool, ToolResult: &result})
		case c.Role == genai.RoleUser && !part.Thought && len(history) == 0:
			history = append(history, agent.Message{Role: agent.RoleUser, Content: part.Text})
		default:
			return nil, errors.New("unexpected ADK history")
		}
	}
	return history, nil
}
