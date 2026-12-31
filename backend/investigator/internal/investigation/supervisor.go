package investigation

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/google/uuid"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/telemetry"
)

const errDelegation stopError = "delegation_error"

// Assignment 由宿主签发。Prior 只携带该专家上一次已验证的必要信号。
type Assignment struct {
	ID        string `json:"task_id"`
	Role      string `json:"role"`
	Objective string `json:"objective"`
	Prior     string `json:"prior,omitempty"`
}

// Finding 是专家可以提交的全部内容。工具原文、证据编号和最终判断由宿主管理。
type Finding struct {
	TaskID string `json:"task_id"`
	Signal string `json:"signal"`
}

type Delegation struct {
	Assignment
	PlannedBy  string `json:"planned_by,omitempty"`
	Signal     string `json:"signal,omitempty"`
	EvidenceID string `json:"evidence_id,omitempty"`
	Failure    string `json:"failure,omitempty"`
}

// ReadProbe 只允许请求当前任务的一次读取。专家拿不到 Registry 或数据源。
type ReadProbe func(tool, filter string) (json.RawMessage, error)

type Specialists interface {
	Investigate(context.Context, Assignment, ReadProbe) (Finding, error)
}

func (s *observations) assign(tool string) Assignment {
	a := Assignment{ID: uuid.NewString()}
	switch tool {
	case "scrape_status":
		a.Role, a.Objective = "monitor", "coverage"
	case "http_overview":
		a.Role, a.Objective = "gateway", "traffic"
	case "route_breakdown":
		a.Role, a.Objective, a.Prior = "gateway", "login", s.signal("http_overview")
	case "error_signals":
		a.Role, a.Objective = "application", "timeouts"
		if s.signal("route_breakdown") == "rate" {
			a.Objective = "limits"
		}
	case "db_pool":
		a.Role, a.Objective = "database", "waits"
	case "backup_freshness":
		a.Role, a.Objective = "backup", "freshness"
	}
	return a
}

// delegate 把已批准的查询留在闭包里。专家独立选择工具和过滤条件，
// 只有与本次授权完全一致时，宿主才使用自己生成的参数调用注册表。
func (s *observations) delegate(ctx context.Context, workers Specialists, registry Registry, call agent.ToolCall, planner string) probeResult {
	task := s.assign(call.Name)
	ctx, span := telemetry.Expert(ctx, task.Role, planner)
	d := &Delegation{Assignment: task, PlannedBy: planner}
	result := probeResult{delegation: d}
	defer func() { span.End(reason(result.err)) }()
	var filter struct {
		Class string `json:"status_class"`
		Kind  string `json:"kind"`
	}
	if task.Role == "" || json.Unmarshal(call.Arguments, &filter) != nil {
		result.err = errDelegation
		return result
	}
	var expected string
	switch call.Name {
	case "route_breakdown":
		expected = filter.Class
	case "error_signals":
		expected = filter.Kind
	}

	// 每份授权各有自己的锁。重复申请使整份回复失效，过期回调不能继续读取。
	var mu sync.Mutex
	var used, closed bool
	read := func(name, arg string) (json.RawMessage, error) {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return nil, errDelegation
		}
		if used || name != call.Name || arg != expected {
			used = true
			result.err = errDelegation
			return nil, errDelegation
		}
		used = true
		result.content, result.err = executeProbe(ctx, registry, call)
		if result.err != nil {
			return nil, result.err
		}
		var payload json.RawMessage
		payload, result.err = workerView(s.book.scope, name, result.content)
		return payload, result.err
	}

	finding, err := workers.Investigate(ctx, task, read)
	mu.Lock()
	defer mu.Unlock()
	closed = true
	if ctx.Err() != nil {
		result.err = ctx.Err()
	}
	// 专家即使忽略错误，工具失败和越权也必须停止本次调查。
	if result.err != nil {
		return result
	}
	if err != nil || !used || finding.TaskID != task.ID || finding.Signal == "" {
		result.err = errDelegation
		return result
	}
	d.Signal = finding.Signal
	return result
}

// workerView 选择允许离开宿主的字段。隐藏目标、窗口、成员和缺失实例名称。
func workerView(scope ops.Scope, tool, content string) (json.RawMessage, error) {
	if len(content) > maxResult {
		return nil, errLimit
	}
	var payload struct {
		Scope ops.Scope `json:"scope"`
	}
	if json.Unmarshal([]byte(content), &payload) != nil || !sameScope(scope, payload.Scope) {
		return nil, errTool
	}
	if tool == "scrape_status" {
		var c ops.Coverage
		if json.Unmarshal([]byte(content), &c) != nil {
			return nil, errTool
		}
		c.Instances.Missing, c.Gateways.Missing = nil, nil
		return json.Marshal(map[string]ops.Sampling{"instances": c.Instances, "gateways": c.Gateways})
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(content), &fields) != nil {
		return nil, errTool
	}
	var keys []string
	switch tool {
	case "http_overview":
		keys = []string{"api", "api_trend"}
	case "route_breakdown":
		keys = []string{"requests", "errors", "p95_ms", "previous_p95_ms"}
	case "error_signals":
		keys = []string{"covered", "timeout", "rate_limit"}
	case "db_pool":
		keys = []string{"waits", "previous_waits"}
	case "backup_freshness":
		var b ops.Backup
		if json.Unmarshal([]byte(content), &b) != nil || b.State != "fresh" && b.State != "stale" && b.State != "unknown" {
			return nil, errTool
		}
		keys = []string{"state"}
	default:
		return nil, errDelegation
	}
	out := make(map[string]json.RawMessage, len(keys))
	for _, k := range keys {
		out[k] = fields[k]
	}
	return json.Marshal(out)
}
