package investigation

import (
	"errors"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
)

// Limits 的零值使用课堂默认上限。
type Limits struct {
	MaxTurns                           int
	Timeout, ModelTimeout, ToolTimeout time.Duration
}

const (
	maxTurns     = 6 // 最后一轮只能提交回答，最多有五轮可申请工具。
	maxArguments = 2 << 10
	maxResult    = 8 << 10
	maxEvidence  = 32 << 10
)

func (l Limits) resolve() (Limits, error) {
	if l.MaxTurns < 0 || l.Timeout < 0 || l.ModelTimeout < 0 || l.ToolTimeout < 0 {
		return Limits{}, errors.New("negative limit")
	}
	if l.MaxTurns == 0 || l.MaxTurns > maxTurns {
		l.MaxTurns = maxTurns
	}
	if l.Timeout == 0 || l.Timeout > 90*time.Second {
		l.Timeout = 90 * time.Second
	}
	if l.ModelTimeout == 0 || l.ModelTimeout > 20*time.Second {
		l.ModelTimeout = 20 * time.Second
	}
	if l.ToolTimeout == 0 || l.ToolTimeout > 5*time.Second {
		l.ToolTimeout = 5 * time.Second
	}
	return l, nil
}

type Usage struct {
	ModelCalls  int
	ToolCalls   int
	Tokens      agent.TokenUsage
	TokensKnown bool
}

// 部分轮次缺少 usage 时只保留已知小计，不能把小计当成总数。
func (u *Usage) record(reply agent.CompletionResponse) {
	if !reply.UsageKnown {
		u.TokensKnown = false
		return
	}
	u.Tokens.InputTokens += reply.Usage.InputTokens
	u.Tokens.OutputTokens += reply.Usage.OutputTokens
	u.Tokens.TotalTokens += reply.Usage.TotalTokens
}
