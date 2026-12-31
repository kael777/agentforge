package adkrun

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"slices"
	"strings"

	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/investigation"
)

// bridge 每次只请求一轮。ADK 提供历史，AgentForge 在调用模型之前扣预算。
type bridge struct {
	name    string
	session *investigation.Session
	prefix  string
	builder *ContextBuilder
	plan    *summaryPlan
	stop    context.CancelCauseFunc
}

func (b *bridge) Name() string                   { return b.name }
func (*bridge) Capabilities() model.Capabilities { return model.Capabilities{} }

func (b *bridge) GenerateContent(ctx context.Context, req *model.LLMRequest, stream bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		if stream {
			yield(nil, errors.New("L4 requires non-streaming mode"))
			return
		}
		history, err := messages(req.Contents, b.prefix)
		if err == nil && b.builder != nil {
			history, err = b.plan.build(ctx, *b.builder, history, b.session.Definitions())
		}
		if err != nil {
			// ADK 可能吞掉 context.Canceled，宿主需要保留摘要中断的原因。
			b.stop(err)
			yield(nil, err)
			return
		}
		reply, err := b.session.Next(ctx, history)
		if err != nil {
			b.stop(err)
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
			content.Parts = []*genai.Part{{FunctionCall: &genai.FunctionCall{ID: b.prefix + call.ID, Name: call.Name, Args: args}}}
		}
		yield(&model.LLMResponse{Content: content}, nil)
	}
}

// 前几轮只带已完成的问答。旧工具结果留在 ADK 会话内，不能当成本轮新证据。
// 从后往前找最近的问题，避免把失败的半轮对话拼到下一次追问里。
func priorTurns(contents []*genai.Content) ([]agent.Message, int) {
	start := -1
	var answer string
	var pairs []agent.Message
	for i := len(contents) - 1; i >= 0 && len(pairs) < 2*historyTurns; i-- {
		c := contents[i]
		if c == nil || len(c.Parts) != 1 || c.Parts[0] == nil {
			continue
		}
		p := c.Parts[0]
		if p.Thought || p.FunctionCall != nil || p.FunctionResponse != nil || strings.TrimSpace(p.Text) == "" {
			continue
		}
		switch c.Role {
		case genai.RoleUser:
			if start < 0 {
				start = i
				continue
			}
			if answer != "" {
				q, a := safePair(p.Text, answer)
				pairs = append(pairs, agent.Message{Role: agent.RoleAssistant, Content: a}, agent.Message{Role: agent.RoleUser, Content: q})
				answer = ""
			}
		case genai.RoleModel:
			if start >= 0 {
				answer = p.Text
			}
		}
	}
	slices.Reverse(pairs)
	return pairs, start
}

// 当前提问保留完整的工具申请与结果，按原 ID 配对。
func messages(contents []*genai.Content, prefix string) ([]agent.Message, error) {
	history, start := priorTurns(contents)
	if start < 0 {
		return nil, errors.New("missing ADK user question")
	}
	for i, c := range contents[start:] {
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
			id, ok := strings.CutPrefix(fc.ID, prefix)
			if !ok {
				return nil, errors.New("unexpected ADK call from another turn")
			}
			call := agent.ToolCall{ID: id, Name: fc.Name, Arguments: args}
			history = append(history, agent.Message{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{call}})
		case part.FunctionResponse != nil:
			fr := part.FunctionResponse
			body, _ := fr.Response["content"].(string)
			failed, _ := fr.Response["is_error"].(bool)
			id, ok := strings.CutPrefix(fr.ID, prefix)
			if !ok {
				return nil, errors.New("unexpected ADK response from another turn")
			}
			result := agent.ToolResult{ToolCallID: id, Name: fr.Name, Content: body, IsError: failed}
			if len(history) == 0 || !history[len(history)-1].MatchesToolResult(result) {
				return nil, errors.New("unpaired ADK tool response")
			}
			history = append(history, agent.Message{Role: agent.RoleTool, ToolResult: &result})
		case c.Role == genai.RoleUser && !part.Thought && i == 0:
			history = append(history, agent.Message{Role: agent.RoleUser, Content: part.Text})
		default:
			return nil, errors.New("unexpected ADK history")
		}
	}
	return history, nil
}
