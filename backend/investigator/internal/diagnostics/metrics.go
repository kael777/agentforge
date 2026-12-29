// Package diagnostics 把宿主已经限定范围的查询封装成只读工具。
package diagnostics

import (
	"context"
	"encoding/json"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/tools"
)

type readTool struct {
	name, description string
	read              func(context.Context) (any, error)
}

func ScrapeStatus(scope ops.Scope, r ops.ScrapeReader) tools.Tool {
	bound := scope.Clone()
	return readTool{"scrape_status", "查看当前窗口中的 API 实例和网关采样覆盖情况", func(ctx context.Context) (any, error) {
		return r.Scrape(ctx, bound)
	}}
}

func HTTPOverview(scope ops.Scope, r ops.HTTPReader) tools.Tool {
	bound := scope.Clone()
	return readTool{"http_overview", "按 API 和网关分别查看当前窗口的请求总数和 5xx 数量，不跨层相加", func(ctx context.Context) (any, error) {
		return r.Overview(ctx, bound)
	}}
}

func (t readTool) Definition() agent.ToolDefinition {
	return agent.ToolDefinition{Name: t.name, Description: t.description,
		InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)}
}

func (t readTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	// 没有参数也要校验。目标、权限和窗口不能来自模型。
	if err := tools.DecodeArguments(args, &struct{}{}); err != nil {
		return "", err
	}
	data, err := t.read(ctx)
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(data)
	return string(body), err
}
