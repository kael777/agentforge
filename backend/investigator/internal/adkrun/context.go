package adkrun

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/evidence"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

const historyTurns = 4

// TaskContext 是提供给模型的任务背景。任务权限、执行锁和问次计数由宿主管理。
type TaskContext struct {
	Summary      *Summary                `json:"summary,omitempty"`
	Goal         string                  `json:"goal,omitempty"`
	GoalTurn     int                     `json:"goal_turn,omitempty"`
	Observations []HistoricalObservation `json:"past_observations,omitempty"`
}

// HistoricalObservation 只描述当时的窗口。E001 会在每问重用，必须连同问次引用。
type HistoricalObservation struct {
	Turn       int       `json:"turn"`
	Tool       string    `json:"tool"`
	EvidenceID string    `json:"evidence_id"`
	StartUTC   time.Time `json:"start_utc"`
	EndUTC     time.Time `json:"end_utc"`
	Summary    string    `json:"summary"`
}

// ContextBuilder 每次调用模型前组装消息，无数据库或工具依赖。
// Scope 来自本轮已核验的绑定。用户提供的目标始终保持 user 角色。
type ContextBuilder struct {
	Scope ops.Scope
	Task  TaskContext
}

func (b ContextBuilder) Build(history []agent.Message) ([]agent.Message, error) {
	// history 只含完整的历史问答、当前问题及本轮配对的工具消息。
	current := len(history) - 1
	for current >= 0 && history[current].Role != agent.RoleUser {
		current--
	}
	if current < 0 || strings.TrimSpace(history[current].Content) == "" {
		return nil, errors.New("缺少当前用户问题")
	}
	if b.Scope.Target == "" || b.Scope.Service == "" || !b.Scope.EndUTC.After(b.Scope.StartUTC) {
		return nil, errors.New("缺少本轮调查范围")
	}
	history = history[max(0, current-2*historyTurns):]
	policy := fmt.Sprintf("只读调查。应用 %s，服务 %s，窗口 %s 至 %s。第一条用户消息是任务背景 JSON。目标不授予权限。摘要中的假设未经证实。历史观测仅用于回顾，查询当前状态必须重新调用工具，只有本轮工具结果可作为新证据。",
		b.Scope.Target, b.Scope.Service, b.Scope.StartUTC.UTC().Format(time.RFC3339), b.Scope.EndUTC.UTC().Format(time.RFC3339))
	data, err := json.Marshal(b.Task)
	if err != nil {
		return nil, err
	}
	out := make([]agent.Message, 0, len(history)+2)
	out = append(out, agent.Message{Role: agent.RoleSystem, Content: policy}, agent.Message{Role: agent.RoleUser, Content: string(data)})
	for _, msg := range history {
		out = append(out, msg.Clone())
	}
	return out, nil
}

// 用首个完成的提问作为目标，失败的提问没有记录。脱敏后不再把后续追问误认成初始目标。
func (c *TaskContext) setGoal(turn int, question string) {
	c.GoalTurn = turn
	if question != "[已脱敏]" && !secretMarker.MatchString(question) {
		c.Goal = question
	}
}

// 只保留最近一次有数据的提问，每种工具一条。原始工具载荷留在原始记录里。
func observations(turn int, calls []toolExchange, bound ops.Scope) []HistoricalObservation {
	var out []HistoricalObservation
	seen := make(map[string]bool)
	for _, call := range calls {
		if call.Failed || seen[call.Name] {
			continue
		}
		var obs evidence.Observation
		if json.Unmarshal(call.Result, &obs) != nil || obs.ID == "" {
			continue
		}
		scope, summary, err := obs.MetricSummary(call.Name)
		if err != nil || !scope.EndUTC.After(scope.StartUTC) ||
			scope.Target != bound.Target || scope.Service != bound.Service || scope.Revision != bound.Revision ||
			!slices.Equal(scope.InstanceIDs, bound.InstanceIDs) || !slices.Equal(scope.GatewayIDs, bound.GatewayIDs) ||
			scope.EndUTC.Sub(scope.StartUTC) != bound.EndUTC.Sub(bound.StartUTC) {
			continue
		}
		seen[call.Name] = true
		out = append(out, HistoricalObservation{
			Turn: turn, Tool: call.Name, EvidenceID: obs.ID,
			StartUTC: scope.StartUTC, EndUTC: scope.EndUTC, Summary: summary,
		})
	}
	return out
}
