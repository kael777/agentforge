package diagnostics

import (
	"context"
	"encoding/json"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/tools"
)

// IncidentReader 只授予固定范围内的只读能力。实现必须允许两个并行读取。
type IncidentReader interface {
	ops.HTTPReader
	ops.ScrapeReader
	Login(context.Context, ops.Scope, string) (ops.LoginRoute, error)
	Signals(context.Context, ops.Scope, string, int) (ops.Signals, error)
	Pool(context.Context, ops.Scope) (ops.Pool, error)
	Backup(context.Context, ops.Scope) (ops.Backup, error)
}

type queryTool struct {
	agent.ToolDefinition
	read func(context.Context, map[string]json.RawMessage) (any, error)
}

func (t queryTool) Definition() agent.ToolDefinition { return t.ToolDefinition }
func (t queryTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var fields map[string]json.RawMessage
	if err := tools.DecodeArguments(args, &fields); err != nil {
		return "", err
	}
	value, err := t.read(ctx, fields)
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(value)
	return string(body), err
}

func IncidentTools(scope ops.Scope, r IncidentReader) (*tools.Registry, error) {
	s := scope.Clone()
	invalid := tools.NewExecutionError(tools.ErrorCodeInvalidArgs, "invalid diagnostic arguments", nil)
	login := queryTool{agent.ToolDefinition{Name: "route_breakdown", Description: "仅查看登录路由的请求分母、状态码与延迟",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"status_class":{"enum":["5xx","429"]}},"required":["status_class"],"additionalProperties":false}`)},
		func(ctx context.Context, args map[string]json.RawMessage) (any, error) {
			var class string
			if len(args) != 1 || json.Unmarshal(args["status_class"], &class) != nil || class != "5xx" && class != "429" {
				return nil, invalid
			}
			return r.Login(ctx, s.Clone(), class)
		}}
	logs := queryTool{agent.ToolDefinition{Name: "error_signals", Description: "查询错误分类计数，timeout 最多 5 类，不返回原始日志",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"kind":{"enum":["timeout","rate_limit","all"]},"limit":{"type":"integer","minimum":1,"maximum":10}},"required":["kind"],"additionalProperties":false}`)},
		func(ctx context.Context, args map[string]json.RawMessage) (any, error) {
			var kind string
			if json.Unmarshal(args["kind"], &kind) != nil || kind != "timeout" && kind != "rate_limit" && kind != "all" {
				return nil, invalid
			}
			limit := 5
			if raw, ok := args["limit"]; ok {
				var n int
				if len(args) != 2 || json.Unmarshal(raw, &n) != nil || n < 1 || n > 10 || kind == "timeout" && n > 5 {
					return nil, invalid
				}
				limit = n
			} else if len(args) != 1 {
				return nil, invalid
			}
			return r.Signals(ctx, s.Clone(), kind, limit)
		}}
	return tools.NewRegistry(ScrapeStatus(s, r), HTTPOverview(s, r), login, logs,
		readTool{"db_pool", "比较全服务连接池等待次数", func(ctx context.Context) (any, error) { return r.Pool(ctx, s.Clone()) }},
		readTool{"backup_freshness", "查询目标服务已计算的备份时效", func(ctx context.Context) (any, error) { return r.Backup(ctx, s.Clone()) }})
}
