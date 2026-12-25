package fake

import (
	"context"
	"errors"
	"sync"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
)

// ErrScriptExhausted is returned when Complete is called after every scripted
// result has already been consumed.
var ErrScriptExhausted = errors.New("fake provider: scripted results exhausted")

// ScriptedResult is one response or error returned by Provider.
type ScriptedResult struct {
	Response agent.CompletionResponse
	Err      error
}

// Reply creates a successful scripted result.
func Reply(response agent.CompletionResponse) ScriptedResult {
	return ScriptedResult{Response: response}
}

// Fail creates a failed scripted result.
func Fail(err error) ScriptedResult {
	return ScriptedResult{Err: err}
}

// Provider is a deterministic LLMProvider for tests and local demos. It
// returns scripted results in order and records each accepted request.
type Provider struct {
	mu       sync.Mutex
	results  []ScriptedResult
	next     int
	requests []agent.CompletionRequest
}

var _ agent.LLMProvider = (*Provider)(nil)

// New creates a fake provider with an ordered response script.
func New(results ...ScriptedResult) *Provider {
	return &Provider{results: append([]ScriptedResult(nil), results...)}
}

// Complete returns the next scripted result.
func (p *Provider) Complete(ctx context.Context, request agent.CompletionRequest) (agent.CompletionResponse, error) {
	if err := ctx.Err(); err != nil {
		return agent.CompletionResponse{}, err
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.next >= len(p.results) {
		return agent.CompletionResponse{}, ErrScriptExhausted
	}

	p.requests = append(p.requests, cloneRequest(request))
	result := p.results[p.next]
	p.next++

	return cloneResponse(result.Response), result.Err
}

// Requests returns a snapshot of the requests accepted by Complete.
func (p *Provider) Requests() []agent.CompletionRequest {
	p.mu.Lock()
	defer p.mu.Unlock()

	requests := make([]agent.CompletionRequest, len(p.requests))
	for i, request := range p.requests {
		requests[i] = cloneRequest(request)
	}
	return requests
}

// Remaining returns the number of scripted results that have not been used.
func (p *Provider) Remaining() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.results) - p.next
}

func cloneRequest(request agent.CompletionRequest) agent.CompletionRequest {
	request.Messages = cloneMessages(request.Messages)
	request.Tools = cloneTools(request.Tools)
	return request
}

func cloneResponse(response agent.CompletionResponse) agent.CompletionResponse {
	response.Message = cloneMessage(response.Message)
	return response
}

func cloneMessages(messages []agent.Message) []agent.Message {
	if messages == nil {
		return nil
	}
	out := make([]agent.Message, len(messages))
	for i, message := range messages {
		out[i] = cloneMessage(message)
	}
	return out
}

func cloneMessage(message agent.Message) agent.Message {
	if message.ToolCalls != nil {
		toolCalls := message.ToolCalls
		message.ToolCalls = make([]agent.ToolCall, len(toolCalls))
		for i, toolCall := range toolCalls {
			toolCall.Arguments = cloneJSON(toolCall.Arguments)
			message.ToolCalls[i] = toolCall
		}
	}
	if message.ToolResult != nil {
		result := *message.ToolResult
		message.ToolResult = &result
	}
	return message
}

func cloneTools(tools []agent.ToolDefinition) []agent.ToolDefinition {
	if tools == nil {
		return nil
	}
	out := make([]agent.ToolDefinition, len(tools))
	for i, tool := range tools {
		tool.InputSchema = cloneJSON(tool.InputSchema)
		out[i] = tool
	}
	return out
}

func cloneJSON(value []byte) []byte {
	return append([]byte(nil), value...)
}
