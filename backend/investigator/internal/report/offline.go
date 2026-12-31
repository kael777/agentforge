package report

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
)

// OfflineWriter 模拟最后一轮模型，只能看到事实投影，不能读账本、场景名或工具。
type OfflineWriter struct{}

func (OfflineWriter) Complete(ctx context.Context, req agent.CompletionRequest) (agent.CompletionResponse, error) {
	var facts []inv.Fact
	var reply agent.CompletionResponse
	if err := ctx.Err(); err != nil {
		return reply, err
	}
	if len(req.Messages) != 2 || json.Unmarshal([]byte(req.Messages[1].Content), &facts) != nil {
		return reply, errors.New("missing facts")
	}
	p := Proposal{NextCheck: "trace"}
	add := func(kind, key string, ids ...string) {
		p.Claims = append(p.Claims, Claim{Kind: kind, FactKey: key, EvidenceIDs: ids})
	}
	var timeout, rising string
	for _, f := range facts {
		switch f.Signal {
		case "gap":
			p.NextCheck = "sampling"
			add("unchecked", "sampling_gap", f.ID)
		case "idle":
			p.NextCheck = "traffic"
			add("confirmed", "api_idle", f.ID)
		case "quiet":
			p.NextCheck = "reproduce"
			add("confirmed", "login_quiet", f.ID)
		case "degraded":
			add("confirmed", "login_degraded", f.ID)
		case "timeout":
			timeout = f.ID
			add("confirmed", "db_timeout", f.ID)
		case "rising":
			rising = f.ID
			add("confirmed", "pool_waits_rising", f.ID)
		case "missing":
			p.NextCheck = "logs"
			add("unchecked", "logs_missing", f.ID)
		case "rate":
			p.NextCheck = "rate"
			if f.Tool == "error_signals" {
				add("confirmed", "rate_events", f.ID)
			}
			if f.Tool == "route_breakdown" {
				add("confirmed", "login_429", f.ID)
			}
		case "fresh", "stale":
			p.NextCheck = "backup"
			add("confirmed", "backup_"+f.Signal, f.ID)
		}
	}
	if timeout != "" && rising != "" {
		add("hypothesis", "pool_pressure", timeout, rising)
	}
	data, err := json.Marshal(p)
	reply.Message = agent.Message{Role: agent.RoleAssistant, Content: string(data)}
	reply.FinishReason = agent.FinishReasonStop
	return reply, err
}
