package adkrun

import (
	"context"
	"encoding/json"
	"errors"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/investigation"
)

// 证据 JSON 原样装入字符串，避免框架往返改变数字和字段。
type toolReply struct {
	Content string `json:"content"`
	IsError bool   `json:"is_error"`
}

func register(registry investigation.Registry, stop context.CancelCauseFunc) ([]tool.Tool, error) {
	var registered []tool.Tool
	for _, def := range registry.Definitions() {
		cfg := functiontool.Config{Name: def.Name, Description: def.Description}
		fn, err := functiontool.New(cfg, func(ctx adkagent.Context, args map[string]any) (toolReply, error) {
			body, err := json.Marshal(args)
			if err != nil {
				stop(err)
				return toolReply{}, errors.New("invalid tool arguments")
			}
			result, err := registry.Execute(ctx, agent.ToolCall{
				ID: ctx.FunctionCallID(), Name: def.Name, Arguments: body,
			})
			if err != nil {
				stop(err)
				return toolReply{}, errors.New("tool execution stopped")
			}
			return toolReply{Content: result.Content, IsError: result.IsError}, nil
		})
		if err != nil {
			return nil, err
		}
		registered = append(registered, fn)
	}
	return registered, nil
}
