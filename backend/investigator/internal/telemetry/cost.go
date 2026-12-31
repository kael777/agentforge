package telemetry

import (
	"context"
	"errors"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"go.opentelemetry.io/otel/attribute"
)

// Rate 表示每百万 Token 的假设美元单价。这里使用整数，乘以 token 数即微美元。
type Rate struct {
	Input  int64 `json:"input_usd_per_million"`
	Output int64 `json:"output_usd_per_million"`
}

func ClassroomRates() map[string]Rate {
	return map[string]Rate{"lab-fast": {1, 3}, "lab-reasoning": {4, 12}, "lab-writer": {2, 6}}
}

// Usage 为 nil 表示提供方没有返回有效用量，和明确返回 0 有不同含义。
type Usage struct {
	Total  int64 `json:"total"`
	Input  int64 `json:"input"`
	Output int64 `json:"output"`
}

type Totals struct {
	Attempts     int   `json:"attempts"`
	Failures     int   `json:"failures"`
	Retries      int   `json:"retries"`
	MissingUsage int   `json:"missing_usage"`
	Unpriced     int   `json:"unpriced"`
	Input        int64 `json:"known_input_tokens"`
	Output       int64 `json:"known_output_tokens"`
	Tokens       int64 `json:"known_tokens"`
	MicroUSD     int64 `json:"known_cost_micro_usd"`
	Complete     bool  `json:"complete"`
}

// 只累计实际的 model span，不累计父 Agent 的子树小计。
func (b *Totals) add(s Span, rate Rate, priced bool) {
	b.Attempts++
	if s.Outcome != "ok" {
		b.Failures++
	}
	if s.Retry {
		b.Retries++
	}
	if s.Usage == nil {
		b.MissingUsage++
	} else {
		b.Input += s.Usage.Input
		b.Output += s.Usage.Output
		b.Tokens += s.Usage.Total
		if priced && s.Usage.Total == s.Usage.Input+s.Usage.Output {
			b.MicroUSD += s.Usage.Input*rate.Input + s.Usage.Output*rate.Output
		} else {
			b.Unpriced++
		}
	}
	b.Complete = b.MissingUsage == 0 && b.Unpriced == 0
}

func (v *View) summarize() {
	v.ByModel = make(map[string]Totals)
	v.Totals = Totals{Complete: true}
	for _, s := range v.Spans {
		if s.Op != "model" {
			continue
		}
		rate, priced := v.Rates[s.Name]
		b := v.ByModel[s.Name]
		b.add(s, rate, priced)
		v.ByModel[s.Name] = b
		v.Totals.add(s, rate, priced)
	}
}

// Complete 包围一次 Provider.Complete，包括失败和重试。绝不记录 messages、工具参数、响应或原始错误。
func Complete(ctx context.Context, provider agent.LLMProvider, req agent.CompletionRequest, retry bool) (agent.CompletionResponse, error) {
	ctx, span := Start(ctx, "model", req.Model)
	reply, err := provider.Complete(ctx, req)
	if span == nil {
		return reply, err
	}
	span.SetAttributes(attribute.Bool("af.retry", retry))
	if reply.UsageKnown && reply.Usage.Valid() {
		span.SetAttributes(attribute.Int("af.total_tokens", reply.Usage.TotalTokens))
		if reply.Usage.TotalTokens == reply.Usage.InputTokens+reply.Usage.OutputTokens {
			span.SetAttributes(attribute.Int("gen_ai.usage.input_tokens", reply.Usage.InputTokens), attribute.Int("gen_ai.usage.output_tokens", reply.Usage.OutputTokens))
		}
	}
	switch {
	case ctx.Err() != nil:
		span.End(Outcome(ctx.Err()))
	case err != nil:
		span.End(Outcome(err))
	case reply.FinishReason == agent.FinishReasonLength:
		span.End("length")
	case reply.FinishReason != agent.FinishReasonStop && reply.FinishReason != agent.FinishReasonToolCalls:
		span.End("invalid_response")
	default:
		span.End("ok")
	}
	return reply, err
}

func Outcome(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	default:
		return "error"
	}
}
