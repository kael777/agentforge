package investigation

import (
	"context"
	"encoding/json"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
)

// LabRouting 在进程内模拟两个端点。cycle 仅用于演练应用专家错误地转回数据库专家。
func LabRouting(staged, cycle bool) *Routing {
	return &Routing{
		Fast: Endpoint{Name: "lab-fast", Provider: labAdvisor(func(task adviceInput) advice {
			if task.Role == "gateway" {
				return advice{Check: "route_breakdown"}
			}
			if cycle && task.Objective == "timeouts" {
				return advice{Check: "error_signals", Delegate: "database"}
			}
			return advice{Check: "error_signals"}
		})},
		Reasoning: Endpoint{Name: "lab-reasoning", Provider: labAdvisor(func(task adviceInput) advice {
			result := advice{Check: "db_pool"}
			if task.NeedLogs {
				result.Delegate = "application"
				if task.Staged {
					result.Check = ""
				}
			}
			return result
		})},
		Staged: staged, MaxDepth: 3, MaxCalls: maxTurns,
	}
}

type labAdvisor func(adviceInput) advice

func (advise labAdvisor) Complete(ctx context.Context, req agent.CompletionRequest) (agent.CompletionResponse, error) {
	var task adviceInput
	var reply agent.CompletionResponse
	if err := ctx.Err(); err != nil {
		return reply, err
	}
	if len(req.Messages) != 2 || json.Unmarshal([]byte(req.Messages[1].Content), &task) != nil {
		return reply, errResponse
	}
	body, err := json.Marshal(advise(task))
	reply.Message = agent.Message{Role: agent.RoleAssistant, Content: string(body)}
	reply.FinishReason = agent.FinishReasonStop
	return reply, err
}
