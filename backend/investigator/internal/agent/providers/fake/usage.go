package fake

import (
	"context"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
)

// WithUsage 给离线课堂模型附上固定的模拟用量。错误响应保留原值。
func WithUsage(provider agent.LLMProvider, input, output int) agent.LLMProvider {
	return sampleUsage{provider, input, output}
}

type sampleUsage struct {
	provider      agent.LLMProvider
	input, output int
}

func (m sampleUsage) Complete(ctx context.Context, req agent.CompletionRequest) (agent.CompletionResponse, error) {
	reply, err := m.provider.Complete(ctx, req)
	if err == nil {
		reply.UsageKnown = true
		reply.Usage = agent.TokenUsage{InputTokens: m.input, OutputTokens: m.output, TotalTokens: m.input + m.output}
	}
	return reply, err
}
