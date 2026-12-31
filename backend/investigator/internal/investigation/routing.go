package investigation

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/kael777/agentforge/backend/investigator/internal/telemetry"
)

// Routing 只存策略与客户端。预算、轨迹和当前路径都属于一次 Run。
type Routing struct {
	Fast, Reasoning    Endpoint
	MaxDepth, MaxCalls int
	Staged             bool
}

func (r Routing) valid() bool {
	return r.MaxDepth >= 1 && r.MaxDepth <= 4 && r.MaxCalls >= 1 && r.MaxCalls <= maxTurns &&
		r.Fast.Provider != nil && strings.TrimSpace(r.Fast.Name) != "" && r.Reasoning.Provider != nil && strings.TrimSpace(r.Reasoning.Name) != ""
}

type CallChain struct {
	TraceID string `json:"trace_id"`
	Hops    []Hop  `json:"hops"`
}

type Hop struct {
	ID        string `json:"id"`
	ParentID  string `json:"parent_id"`
	Round     int    `json:"round"`
	Depth     int    `json:"depth"`
	Role      string `json:"role"`
	Objective string `json:"objective"`
	Tier      string `json:"tier"`
	Model     string `json:"model,omitempty"`
	Called    bool   `json:"called"`
	Check     string `json:"check,omitempty"`
	Outcome   string `json:"outcome"`
}

func newChain() *CallChain { return &CallChain{TraceID: uuid.NewString()} }

// 规划顺序与证据登记顺序可以不同。按轮次与工具名关联，不能按数组下标关联。
func (c *CallChain) planner(round int, tool string) string {
	for _, hop := range c.Hops {
		if hop.Round == round && (hop.Tier == "rules" || hop.Check == tool) {
			return hop.ID
		}
	}
	return ""
}

// 只允许主管创建任务。编号用于追踪，角色与目标才用于识别同一轮中的重复请求。
type routeTask struct {
	Role      string `json:"role"`
	Objective string `json:"objective"`
}

func (c *CallChain) begin(t routeTask, round, depth int, parent, tier, model string) *Hop {
	c.Hops = append(c.Hops, Hop{ID: fmt.Sprintf("C%03d", len(c.Hops)+1), ParentID: parent, Round: round, Depth: depth,
		Role: t.Role, Objective: t.Objective, Tier: tier, Model: model})
	return &c.Hops[len(c.Hops)-1]
}

type adviceInput struct {
	routeTask
	NeedLogs bool `json:"need_logs,omitempty"`
	Staged   bool `json:"staged,omitempty"`
}

type advice struct {
	Check    string `json:"check,omitempty"`
	Delegate string `json:"delegate,omitempty"`
}

const advicePrompt = `你参与一次只读排障规划。只返回 JSON，字段 check 和 delegate 至少填一项。禁止填写工具参数、预算或调用链。
gateway/login 选 route_breakdown。application/limits 或 application/timeouts 选 error_signals。
database/waits 选 db_pool。若 need_logs 为真，再用 delegate 请 application 补查。若此时 staged 为真，先只委派，不查连接池。
只有 database/waits 和 application/timeouts 可相互委派。`

// 只解码两种提案。角色、模型名、任务编号、权限、深度均不由模型指定。
func decodeAdvice(fields map[string]json.RawMessage) (advice, error) {
	var a advice
	if len(fields) == 0 {
		return a, errResponse
	}
	for key, value := range fields {
		var v string
		if json.Unmarshal(value, &v) != nil || v == "" {
			return advice{}, errResponse
		}
		switch key {
		case "check":
			a.Check = v
		case "delegate":
			a.Delegate = v
		default:
			return advice{}, errResponse
		}
	}
	return a, nil
}

// 同一个角色可承担不同目标。只开放当前目标的探针与协作边。
func (t routeTask) authorize(a advice) (routeTask, error) {
	const denied stopError = "route_denied"
	var tool string
	var peer routeTask
	switch t {
	case routeTask{"gateway", "login"}:
		tool = "route_breakdown"
	case routeTask{"application", "limits"}:
		tool = "error_signals"
	case routeTask{"database", "waits"}:
		tool = "db_pool"
		peer = routeTask{"application", "timeouts"}
	case routeTask{"application", "timeouts"}:
		tool = "error_signals"
		peer = routeTask{"database", "waits"}
	default:
		return routeTask{}, denied
	}
	if a.Check != "" && a.Check != tool {
		return routeTask{}, denied
	}
	switch a.Delegate {
	case "":
		return routeTask{}, nil
	case t.Role:
		return t, nil // 交给统一的路径检测，保留被拒绝的那一跳。
	case peer.Role:
		return peer, nil
	default:
		return routeTask{}, denied
	}
}

// plan 只收集提案。整条链结束后，Workflow 才会 compile、预扣工具次数和执行。
func (router Routing) plan(ctx context.Context, l Limits, r *Report, s *observations, remaining int, recheck func() error) (Plan, error) {
	round := len(r.Rounds) + 1
	chain := r.Chain
	if r.Goal == Backup || len(s.facts) == 0 {
		plan := Plan{"baseline", []string{"scrape_status", "http_overview"}}
		if r.Goal == Backup {
			plan = Plan{"backup", []string{"backup_freshness"}}
		}
		plan.Steps = plan.Steps[:min(remaining, len(plan.Steps))]
		hop := chain.begin(routeTask{"supervisor", plan.Hypothesis}, round, 0, "", "rules", "")
		_, span := telemetry.Plan(ctx, hop.Role, hop.ID)
		hop.Outcome = "plan"
		span.End(hop.Outcome)
		return plan, nil
	}

	var current routeTask
	var plan Plan
	switch s.signal("route_breakdown") {
	case "":
		current = routeTask{"gateway", "login"}
		plan.Hypothesis = "route"
	case "rate":
		current = routeTask{"application", "limits"}
		plan.Hypothesis = "rate"
	case "degraded":
		current = routeTask{"database", "waits"}
		if s.signal("db_pool") != "" {
			current = routeTask{"application", "timeouts"}
		}
		plan.Hypothesis = "pool"
	default:
		return Plan{}, errResponse
	}

	// 一次提案最多有一个后继。因此 for 循环里的路径就是本轮的活跃祖先链。
	seen := make(map[routeTask]bool)
	parent := "supervisor"
	for depth := 1; ; depth++ {
		if err := ctx.Err(); err != nil {
			return Plan{}, err
		}
		tier, endpoint := "fast", router.Fast
		input := adviceInput{routeTask: current}
		if current.Role == "database" {
			tier, endpoint = "reasoning", router.Reasoning
			input.NeedLogs = s.signal("error_signals") == ""
			input.Staged = router.Staged || remaining == 1
		}
		hop := chain.begin(current, round, depth, parent, tier, endpoint.Name)
		// 委派的下一跳继承新的上下文。逆序结束各层，保留真实的规划父子关系。
		var span *telemetry.Segment
		ctx, span = telemetry.Plan(ctx, hop.Role, hop.ID)
		defer func() { span.End(hop.Outcome) }()
		reject := func(err error) (Plan, error) { hop.Outcome = reason(err); return Plan{}, err }
		switch {
		case seen[current]:
			return reject(stopError("cycle"))
		case current.Role == "application" && s.signal("error_signals") != "" || current.Role == "database" && s.signal("db_pool") != "":
			return reject(stopError("no_progress"))
		case depth > router.MaxDepth:
			return reject(stopError("depth_limit"))
		case r.Usage.ModelCalls >= min(l.MaxTurns, router.MaxCalls):
			return reject(stopError("model_limit"))
		}
		seen[current] = true
		before := r.Usage.ModelCalls
		raw, err := endpoint.request(ctx, l, &r.Usage, advicePrompt, input)
		hop.Called = r.Usage.ModelCalls > before
		if err != nil {
			return reject(err)
		}
		suggestion, err := decodeAdvice(raw)
		if err != nil {
			return reject(err)
		}
		next, err := current.authorize(suggestion)
		if err != nil {
			return reject(err)
		}
		if input.Staged && input.NeedLogs && suggestion.Check != "" {
			return reject(stopError("route_denied"))
		}
		if suggestion.Check != "" {
			hop.Check = suggestion.Check
			plan.Steps = append(plan.Steps, suggestion.Check)
		}
		if next.Role == "" {
			// 受托方的检查先登记。与 L5 的线索、反证编号保持一致。
			slices.Reverse(plan.Steps)
			hop.Outcome = "plan"
			return plan, nil
		}
		if err := recheck(); err != nil {
			return reject(err)
		}
		hop.Outcome = "delegate"
		parent, current = hop.ID, next
	}
}
