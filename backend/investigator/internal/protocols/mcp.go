// Package protocols 把同一次离线调查的工具边界和任务边界分别接到 MCP 与 A2A。
package protocols

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/diagnostics"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/tools"
)

var errTool = errors.New("MCP diagnostic unavailable")

// NewToolServer 在启动时限定站点和窗口，枚举已有注册表，不接受客户端改写 scope。
func NewToolServer(scope ops.Scope, reader diagnostics.IncidentReader) (*mcp.Server, error) {
	registry, err := diagnostics.IncidentTools(scope, reader)
	if err != nil {
		return nil, err
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "agentforge-readonly", Version: "1.0.0"}, nil)
	for _, d := range registry.Definitions() {
		// 保留原始参数，交给原工具的重复键、枚举和组合约束检查。
		tool := &mcp.Tool{Name: d.Name, Description: d.Description, InputSchema: d.InputSchema, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}
		server.AddTool(tool, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			args := req.Params.Arguments
			if len(args) == 0 {
				args = json.RawMessage("{}")
			}
			if len(args) > 2048 {
				return failedTool(), nil
			}
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			result, err := registry.Execute(ctx, agent.ToolCall{ID: uuid.NewString(), Name: d.Name, Arguments: args})
			if err != nil || result.IsError || len(result.Content) > 8192 {
				return failedTool(), nil
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: result.Content}}, StructuredContent: json.RawMessage(result.Content)}, nil
		})
	}
	return server, nil
}

func failedTool() *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "只读查询失败，请检查参数与调查范围。"}}}
}

// Tools 实现 investigation.Registry。只在连接时发现工具，调用仍需经过宿主的计划校验。
type Tools struct {
	session *mcp.ClientSession
	defs    []agent.ToolDefinition
}

func OpenTools(ctx context.Context, transport mcp.Transport) (*Tools, error) {
	client := mcp.NewClient(&mcp.Implementation{Name: "agentforge-investigator", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		return nil, err
	}
	t := &Tools{session: session}
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			session.Close()
			return nil, err
		}
		if tool == nil || tool.Annotations == nil || !tool.Annotations.ReadOnlyHint || tool.Name == "" || t.has(tool.Name) || len(t.defs) >= 32 {
			session.Close()
			return nil, errTool
		}
		schema, err := json.Marshal(tool.InputSchema)
		if err != nil || len(schema) > 8192 || tools.ValidateArguments(schema) != nil {
			session.Close()
			return nil, errTool
		}
		t.defs = append(t.defs, agent.ToolDefinition{Name: tool.Name, Description: tool.Description, InputSchema: schema})
	}
	return t, nil
}

func (t *Tools) has(name string) bool {
	return slices.ContainsFunc(t.defs, func(d agent.ToolDefinition) bool { return d.Name == name })
}

func (t *Tools) Close() error { return t.session.Close() }
func (t *Tools) Definitions() []agent.ToolDefinition {
	defs := slices.Clone(t.defs)
	for i := range defs {
		defs[i].InputSchema = slices.Clone(defs[i].InputSchema)
	}
	return defs
}

func (t *Tools) Execute(ctx context.Context, call agent.ToolCall) (agent.ToolResult, error) {
	out := agent.ToolResult{Name: call.Name, ToolCallID: call.ID, IsError: true}
	if call.ID == "" || !t.has(call.Name) || tools.ValidateArguments(call.Arguments) != nil {
		return out, errTool
	}
	res, err := t.session.CallTool(ctx, &mcp.CallToolParams{Name: call.Name, Arguments: call.Arguments})
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if err != nil || res == nil || res.IsError || res.StructuredContent == nil {
		return out, errTool
	}
	body, err := json.Marshal(res.StructuredContent)
	if err != nil || len(body) > 8192 || tools.ValidateArguments(body) != nil {
		return out, errTool
	}
	out.Content = string(body)
	out.IsError = false
	return out, nil
}
