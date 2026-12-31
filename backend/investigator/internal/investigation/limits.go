package investigation

import (
	"errors"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
)

// Limits 的零值使用课堂默认上限，且不重试。
type Limits struct {
	MaxTurns                           int
	MaxModelRetries                    int // 整次调查共享，0 表示模型超时后直接停止。
	Timeout, ModelTimeout, ToolTimeout time.Duration
}

const (
	// ModelOutputTokens 供请求构建和上下文预算共同使用。
	ModelOutputTokens = 1024
	maxTurns          = 6 // 最后一轮只能提交回答，最多有五轮可申请工具。
	maxModelRetries   = 2
	maxArguments      = 2 << 10
	maxResult         = 8 << 10
	maxEvidence       = 32 << 10
)

func (l Limits) resolve() (Limits, error) {
	if l.MaxTurns < 0 || l.MaxModelRetries < 0 || l.Timeout < 0 || l.ModelTimeout < 0 || l.ToolTimeout < 0 {
		return Limits{}, errors.New("negative limit")
	}
	if l.MaxTurns == 0 || l.MaxTurns > maxTurns {
		l.MaxTurns = maxTurns
	}
	l.MaxModelRetries = min(l.MaxModelRetries, maxModelRetries, l.MaxTurns-1)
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
	ModelCalls   int // 包含重试的请求总数。
	ModelRetries int
	ToolCalls    int // 包含缓存命中的工具申请次数。
	CacheHits    int
	Tokens       agent.TokenUsage
	TokensKnown  bool
}

// 先判断是否值得等待重试，真正发出请求前再检查一次。
func (u Usage) canRequest(l Limits, retry bool) bool {
	return u.ModelCalls < l.MaxTurns && (!retry || u.ModelRetries < l.MaxModelRetries)
}

// reserveModel 在每次 Complete 前预扣，失败或超时都不退还。
func (u *Usage) reserveModel(l Limits, retry bool) error {
	if !u.canRequest(l, retry) {
		return errLimit
	}
	if u.ModelCalls == 0 {
		u.TokensKnown = true
	}
	u.ModelCalls++
	if retry {
		u.ModelRetries++
	}
	return nil
}

// 部分轮次缺少 usage 时只保留已知小计，不能把小计当成总数。
func (u *Usage) record(reply agent.CompletionResponse) {
	if !reply.UsageKnown || !reply.Usage.Valid() {
		u.TokensKnown = false
		return
	}
	u.Tokens.InputTokens += reply.Usage.InputTokens
	u.Tokens.OutputTokens += reply.Usage.OutputTokens
	u.Tokens.TotalTokens += reply.Usage.TotalTokens
}
