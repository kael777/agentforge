package investigation

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/telemetry"
	"github.com/kael777/agentforge/backend/investigator/internal/tools"
)

// Goal 由宿主选择。模型无权把登录调查改成备份调查。
type Goal string

const (
	Login  Goal = "login"
	Backup Goal = "backup"
)

type Plan struct {
	Hypothesis string   `json:"hypothesis"`
	Steps      []string `json:"steps"`
}

// 每次只发送可信的短事实与上一次复核。范围、原始观测、场景名留在宿主。
type planningFrame struct {
	Goal      Goal        `json:"goal"`
	Facts     []Fact      `json:"facts"`
	Review    *Assessment `json:"review,omitempty"`
	Remaining int         `json:"remaining"`
}

const planningPrompt = `你负责只读排障规划，输出一个 JSON 对象 {"hypothesis":"baseline","steps":["scrape_status","http_overview"]}。
每轮选 1～2 项尚未完成且相互独立的检查，不超过 remaining。只选工具名，不写参数、证据或结论。
login 目标：先 baseline 核对采样与 HTTP，再 route 用 route_breakdown 定位登录路由。
路由出现 rate 时用 rate 查 error_signals。出现 degraded 时用 pool 查 error_signals、db_pool 交叉验证。
backup 目标：仅用 backup 查 backup_freshness。`

func (w Workflow) plan(ctx context.Context, l Limits, usage *Usage, frame planningFrame) (Plan, error) {
	var p Plan
	raw, err := (Endpoint{Name: w.ModelName, Provider: w.Model}).request(ctx, l, usage, planningPrompt, frame)
	if err != nil {
		return p, err
	}
	if len(raw) != 2 ||
		json.Unmarshal(raw["hypothesis"], &p.Hypothesis) != nil || json.Unmarshal(raw["steps"], &p.Steps) != nil ||
		len(p.Steps) == 0 || len(p.Steps) > 2 {
		return Plan{}, errResponse
	}
	return p, nil
}

// Endpoint 把模型名和适配器绑定。所有规划方共享同一套预算与协议检查。
type Endpoint struct {
	Name     string
	Provider agent.LLMProvider
}

func (e Endpoint) request(ctx context.Context, l Limits, usage *Usage, prompt string, input any) (map[string]json.RawMessage, error) {
	data, err := e.RequestProposal(ctx, l, usage, prompt, input)
	if err != nil {
		return nil, err
	}
	// 精确匹配键名，拒绝重复键、额外字段和 Go 默认允许的大小写别名。
	var raw map[string]json.RawMessage
	if tools.DecodeArguments(data, &raw) != nil {
		return nil, errResponse
	}
	return raw, nil
}

// RequestProposal 共用规划阶段的预算和超时。保留原始字节供上层校验嵌套对象。
func (e Endpoint) RequestProposal(ctx context.Context, limits Limits, usage *Usage, prompt string, input any) (json.RawMessage, error) {
	l, err := limits.resolve()
	if err != nil || usage == nil || e.Name == "" || e.Provider == nil {
		return nil, errResponse
	}
	data, err := json.Marshal(input)
	if err != nil {
		return nil, errResponse
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := usage.reserveModel(l, false); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, l.ModelTimeout)
	defer cancel()
	reply, err := telemetry.Complete(ctx, e.Provider, agent.CompletionRequest{
		Model: e.Name, MaxOutputTokens: ModelOutputTokens,
		Messages: []agent.Message{{Role: agent.RoleSystem, Content: prompt}, {Role: agent.RoleUser, Content: string(data)}},
	}, false)
	usage.record(reply)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, stopError("model_error")
	}
	m := reply.Message
	if reply.FinishReason != agent.FinishReasonStop || m.Role != agent.RoleAssistant || len(m.ToolCalls) != 0 || m.ToolResult != nil {
		return nil, errResponse
	}
	if len(m.Content) > maxArguments {
		return nil, errLimit
	}
	return json.RawMessage(m.Content), nil
}

// OfflinePlanner 用规则模拟一次模型请求，按观测选下一批检查，不能访问数据源。
type OfflinePlanner struct {
	// Staged 先看日志，再决定是否还值得查询连接池。
	Staged bool
}

func (planner OfflinePlanner) Complete(ctx context.Context, req agent.CompletionRequest) (agent.CompletionResponse, error) {
	var frame planningFrame
	var reply agent.CompletionResponse
	if err := ctx.Err(); err != nil {
		return reply, err
	}
	if len(req.Messages) != 2 || json.Unmarshal([]byte(req.Messages[1].Content), &frame) != nil || frame.Remaining < 1 {
		return reply, errResponse
	}
	done := make(map[string]string)
	for _, f := range frame.Facts {
		done[f.Tool] = f.Signal
	}
	var p Plan
	switch {
	case frame.Goal == Backup:
		p = Plan{"backup", []string{"backup_freshness"}}
	case done["scrape_status"] == "" || done["http_overview"] == "":
		p.Hypothesis = "baseline"
		for _, name := range []string{"scrape_status", "http_overview"} {
			if done[name] == "" {
				p.Steps = append(p.Steps, name)
			}
		}
	case done["route_breakdown"] == "":
		p = Plan{"route", []string{"route_breakdown"}}
	case done["route_breakdown"] == "rate":
		p = Plan{"rate", []string{"error_signals"}}
	default:
		p.Hypothesis = "pool"
		for _, name := range []string{"error_signals", "db_pool"} {
			if done[name] == "" {
				p.Steps = append(p.Steps, name)
				if planner.Staged {
					break
				}
			}
		}
	}
	p.Steps = p.Steps[:min(len(p.Steps), frame.Remaining)]
	body, err := json.Marshal(p)
	reply.FinishReason = agent.FinishReasonStop
	reply.Message = agent.Message{Role: agent.RoleAssistant, Content: string(body)}
	return reply, err
}

// compile 把不可信提案编译成一批受限的调用。只看上一轮已完成的依赖，
// 因此不能把前置检查和依赖它的操作塞进同一批。
func (s *observations) compile(goal Goal, p Plan, remaining int) ([]agent.ToolCall, error) {
	if len(p.Steps) > remaining {
		return nil, errLimit
	}
	hypothesis, allowed := s.allowedSteps(goal)
	if p.Hypothesis != hypothesis {
		return nil, errResponse
	}
	var batch []agent.ToolCall
	for _, step := range p.Steps {
		args, ok := allowed[step]
		if !ok || s.signal(step) != "" {
			return nil, errResponse
		}
		delete(allowed, step)
		batch = append(batch, agent.ToolCall{ID: fmt.Sprintf("probe-%d", len(s.facts)+len(batch)+1), Name: step, Arguments: json.RawMessage(args)})
	}
	return batch, nil
}

func (s *observations) allowedSteps(goal Goal) (string, map[string]string) {
	allowed := make(map[string]string)
	var hypothesis string
	switch {
	case goal == Backup:
		hypothesis = "backup"
		allowed["backup_freshness"] = "{}"
	case s.signal("scrape_status") == "" || s.signal("http_overview") == "":
		hypothesis = "baseline"
		allowed["scrape_status"] = "{}"
		allowed["http_overview"] = "{}"
	case s.signal("route_breakdown") == "":
		hypothesis = "route"
		allowed["route_breakdown"] = fmt.Sprintf(`{"status_class":%q}`, s.class())
	case s.signal("route_breakdown") == "rate":
		hypothesis = "rate"
		allowed["error_signals"] = `{"kind":"rate_limit","limit":5}`
	case s.signal("route_breakdown") == "degraded":
		hypothesis = "pool"
		allowed["error_signals"] = `{"kind":"timeout","limit":5}`
		allowed["db_pool"] = "{}"
	}
	return hypothesis, allowed
}
