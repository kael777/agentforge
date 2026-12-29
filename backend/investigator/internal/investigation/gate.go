package investigation

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/diagnostics"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/tools"
)

// Gate 只供单次调查串行使用。Registry 负责派发，Gate 负责本次调查的限制。
type Gate struct {
	registry  *tools.Registry
	limits    Limits
	book      ledger
	calls     int
	ids       map[string]bool
	cache     map[string]string
	last      string
	repeated  bool
	corrected bool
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
		ids: make(map[string]bool), cache: make(map[string]string)}, nil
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
	g.calls++ // 即使复用结果或参数有误，也占用一个申请名额。

	// L3 的两个工具只接受 {}。必须先确认空对象，新参数绝不能命中旧缓存。
	// 引入带参数的工具时，键还需包含通过校验并规范化的参数。
	var args map[string]json.RawMessage
	if err := json.Unmarshal(call.Arguments, &args); err != nil {
		return empty, errResponse
	}
	if body, ok := g.cache[call.Name]; ok && len(args) == 0 {
		if g.last == call.Name && g.repeated {
			return empty, errRepeatQuery
		}
		g.repeated = g.last == call.Name
		g.last = call.Name
		return agent.ToolResult{ToolCallID: call.ID, Name: call.Name, Content: body}, nil
	}
	g.last, g.repeated = call.Name, false

	ctx, cancel := context.WithTimeout(ctx, g.limits.ToolTimeout)
	defer cancel()
	result, err := g.registry.Execute(ctx, call)
	if ctx.Err() != nil {
		return empty, ctx.Err()
	}
	if err != nil {
		var execErr *tools.ExecutionError
		if len(args) > 0 && !g.corrected && errors.As(err, &execErr) && execErr.Code == tools.ErrorCodeInvalidArgs {
			g.corrected = true
			g.last = ""
			result.Content = `{"error":{"code":"invalid_arguments","message":"expected {}"}}`
			return result, nil
		}
		return empty, errors.Join(errTool, err)
	}
	if result.IsError || result.ToolCallID != call.ID || result.Name != call.Name {
		return empty, errTool
	}
	result.Content, err = g.book.add(call.Name, result.Content)
	if err != nil {
		return empty, err
	}
	g.cache[call.Name] = result.Content
	return result, nil
}
