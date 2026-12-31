package adkrun

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/investigation"
)

// TokenBudget 是单次请求的上下文预算。零值使用课堂参数。
type TokenBudget struct {
	Window int
	Margin int
}

var ErrContextBudget = errors.New("上下文预算不足，无法容纳本轮必需消息")

// 离线练习按序列化后的 UTF-8 字节数估算，含消息、工具描述和参数。
// 这里用偏保守的估算演示控制流，实际计费应读取模型返回的 Usage。
func (b TokenBudget) measure(messages []agent.Message, tools []agent.ToolDefinition, reserve int) (used, limit int, err error) {
	if b == (TokenBudget{}) {
		b = TokenBudget{Window: 8192, Margin: 512}
	}
	if reserve <= 0 || b.Margin < 0 || b.Window <= b.Margin || b.Window-b.Margin <= reserve {
		return 0, 0, ErrContextBudget
	}
	raw, err := json.Marshal(struct {
		Messages []agent.Message        `json:"messages"`
		Tools    []agent.ToolDefinition `json:"tools,omitempty"`
	}{messages, tools})
	return len(raw), b.Window - b.Margin - reserve, err
}

type SummaryOptions struct {
	Budget     TokenBudget
	Summarizer Summarizer
}

type TaskOption func(*taskHost)

// WithSummary 对内存和 SQLite 两条路径使用相同的设置。
func WithSummary(opts SummaryOptions) TaskOption {
	return func(h *taskHost) { h.summary = opts }
}

// summaryPlan 只属于当前一次 Ask。工具返回后重新计量，已处理的问次不再送给摘要器。
type summaryPlan struct {
	summaryState
	settings SummaryOptions
}

func (p *summaryPlan) build(ctx context.Context, b ContextBuilder, history []agent.Message, tools []agent.ToolDefinition) ([]agent.Message, error) {
	summarizer := p.settings.Summarizer
	if summarizer == nil {
		summarizer = ExtractiveSummarizer{}
	}
	current := len(history) - 1
	for current >= 0 && history[current].Role != agent.RoleUser {
		current--
	}
	if current < 0 {
		return nil, errors.New("缺少当前问题")
	}
	// 四轮上限与 token 阈值独立生效。即使本次消息都很短也不要丢掉将滑出窗口的观测。
	for len(p.pending) > historyTurns {
		n := min(maxSummaryBatch, len(p.pending)-historyTurns)
		if err := p.advance(ctx, summarizer, n); err != nil {
			return nil, err
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if p.previous.Through != 0 {
			b.Task.Summary = &p.previous
		}
		// ADK 已将历史转换为一问一答；当前问题后面的全部工具链始终保留。
		start := current - 2*len(p.pending)
		if start < 0 {
			return nil, errors.New("未摘要问次与会话历史不一致")
		}
		msgs, err := b.Build(history[start:])
		if err != nil {
			return nil, err
		}
		used, limit, err := p.settings.Budget.measure(msgs, tools, investigation.ModelOutputTokens)
		if err != nil {
			return nil, err
		}
		// 达到 80% 时提前压缩，尽量保留最后一组问答。超硬上限时最后一组也可压缩。
		if used <= limit && (used < limit-limit/5 || len(p.pending) <= 1) {
			return msgs, nil
		}
		// 跨任务资料是可选背景。先移除最弱的命中，再考虑压缩本任务原文。
		if n := len(b.Task.Memories); n > 0 {
			b.Task.Memories = b.Task.Memories[:n-1]
			continue
		}
		if len(p.pending) == 0 {
			return nil, ErrContextBudget
		}
		if err := p.advance(ctx, summarizer, 1); err != nil {
			return nil, err
		}
	}
}
