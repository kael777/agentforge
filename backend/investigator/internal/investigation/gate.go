package investigation

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/diagnostics"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/telemetry"
	"github.com/kael777/agentforge/backend/investigator/internal/tools"
)

// 每个 Gate 已锁定目标和窗口。调用 ID 用于配对，不参与查询去重。
type queryKey struct {
	tool      string
	arguments string
}

// Gate 只供单次调查串行使用。Registry 负责派发，Gate 负责本次调查的限制。
type Gate struct {
	registry    *tools.Registry
	limits      Limits
	book        ledger
	calls       int
	ids         map[string]bool
	cache       map[queryKey]string
	cacheHits   int
	last        queryKey
	consecutive int
	corrected   bool
}

func NewGate(scope ops.Scope, reader MetricsReader, limits Limits) (*Gate, error) {
	limits, err := limits.resolve()
	if err != nil {
		return nil, err
	}
	if reader == nil {
		return nil, errors.New("missing metrics reader")
	}
	registry, err := tools.NewRegistry(diagnostics.HTTPOverview(scope, reader), diagnostics.ScrapeStatus(scope, reader))
	if err != nil {
		return nil, err
	}
	return &Gate{registry: registry, limits: limits, book: ledger{scope: scope.Clone()},
		ids: make(map[string]bool), cache: make(map[queryKey]string)}, nil
}

func (g *Gate) Definitions() []agent.ToolDefinition { return g.registry.Definitions() }

func (g *Gate) Execute(ctx context.Context, call agent.ToolCall) (agent.ToolResult, error) {
	var empty agent.ToolResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if g.calls >= g.limits.MaxTurns-1 || len(call.Arguments) > maxArguments {
		return empty, errLimit
	}
	if strings.TrimSpace(call.ID) == "" || tools.ValidateArguments(call.Arguments) != nil {
		return empty, errResponse
	}
	if g.ids[call.ID] {
		return empty, errRepeatID
	}
	g.ids[call.ID] = true
	g.calls++ // 缓存命中、参数纠错和因连续重复被拦截的申请也占名额。

	// 先拒绝重复键，再统一空白和顶层字段顺序。只有通过工具校验的成功结果能进入缓存。
	var args map[string]json.RawMessage
	if err := json.Unmarshal(call.Arguments, &args); err != nil {
		return empty, errResponse
	}
	canonical, err := json.Marshal(args)
	if err != nil {
		return empty, errResponse
	}
	key := queryKey{tool: call.Name, arguments: string(canonical)}
	if key != g.last {
		g.last, g.consecutive = key, 0
	}
	g.consecutive++
	if g.consecutive >= 3 {
		return empty, errRepeatQuery
	}
	if body, ok := g.cache[key]; ok {
		g.cacheHits++
		return agent.ToolResult{ToolCallID: call.ID, Name: call.Name, Content: body}, nil
	}

	ctx, cancel := context.WithTimeout(ctx, g.limits.ToolTimeout)
	defer cancel()
	result, err := executeRegistry(ctx, g.registry, call)
	if ctx.Err() != nil {
		return empty, ctx.Err()
	}
	if err == errTool {
		return empty, errTool
	}
	if err != nil {
		var execErr *tools.ExecutionError
		if len(args) > 0 && !g.corrected && errors.As(err, &execErr) && execErr.Code == tools.ErrorCodeInvalidArgs {
			g.corrected = true
			result.Content = `{"error":{"code":"invalid_arguments","message":"expected {}"}}`
			return result, nil
		}
		return empty, errors.Join(errTool, err)
	}
	result.Content, err = g.book.add(call.Name, result.Content)
	if err != nil {
		return empty, err
	}
	g.cache[key] = result.Content
	return result, nil
}

// 手写循环与 Supervisor 共用同一执行边界。缓存命中和提前拦截都不会到达这里。
func executeRegistry(ctx context.Context, registry Registry, call agent.ToolCall) (agent.ToolResult, error) {
	ctx, span := telemetry.Start(ctx, "tool", call.Name)
	reply, err := registry.Execute(ctx, call)
	switch {
	case ctx.Err() != nil:
		err = ctx.Err()
	case err == nil && (reply.IsError || reply.ToolCallID != call.ID || reply.Name != call.Name):
		err = errTool
	}
	// 让 Gate 保留原始错误做参数纠正，Trace 只接收受控的原因码。
	outcome := telemetry.Outcome(err)
	switch outcome {
	case "ok":
		outcome = "stop"
	case "error":
		outcome = "tool_error"
	}
	span.End(outcome)
	return reply, err
}
