// L4 用真实的 ADK Runner 调度本地模型与只读工具。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"google.golang.org/adk/v2/session"

	"github.com/kael777/agentforge/backend/investigator/internal/adkrun"
	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/evidence"
	"github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) != 1 {
		return errors.New("go run ./cmd/l4 demo/shop|demo/blog")
	}
	target, err := ops.ParseTarget(args[0])
	if err != nil {
		return err
	}
	reader := source.Metrics{Sites: source.Fixture{}}
	scope, err := reader.Bind(ctx, target, 15*time.Minute)
	if err != nil {
		return err
	}

	fmt.Fprintln(out, "L4 · Google ADK Go · 离线模型 ·", scope.Target)
	r := adkrun.Runner{
		Reader: reader, Model: offline{}, ModelName: "offline",
		OnEvent: func(event *session.Event) {
			for c := range event.FunctionCalls() {
				fmt.Fprintf(out, "[FunctionCall] %s  %s\n", c.ID, c.Name)
			}
			for res := range event.FunctionResponses() {
				fmt.Fprintf(out, "[FunctionResponse] %s  %s\n", res.ID, res.Name)
			}
		},
	}
	result, err := r.Run(ctx, investigation.Request{Question: "最近 15 分钟 API 有多少请求和 5xx？", Scope: scope})
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "[FinalResponse]", result.Proposal)
	fmt.Fprintf(out, "模型 %d 次，工具申请 %d 次，证据 %d 份\n", result.Usage.ModelCalls, result.Usage.ToolCalls, len(result.Evidence))
	return nil
}

// offline 不持有读取器，只能根据 ADK 回传的工具结果回答。
type offline struct{}

func (offline) Complete(ctx context.Context, req agent.CompletionRequest) (agent.CompletionResponse, error) {
	var empty agent.CompletionResponse
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	msg := agent.Message{Role: agent.RoleAssistant}
	if len(req.Messages) == 1 {
		msg.ToolCalls = []agent.ToolCall{{ID: "c1", Name: "http_overview", Arguments: json.RawMessage("{}")}}
		return agent.CompletionResponse{Message: msg, FinishReason: agent.FinishReasonToolCalls}, nil
	}
	if len(req.Messages) != 3 || req.Messages[2].ToolResult == nil {
		return empty, errors.New("missing ADK tool history")
	}
	var obs evidence.Observation
	var data ops.Overview
	if json.Unmarshal([]byte(req.Messages[2].ToolResult.Content), &obs) != nil || obs.ID == "" || json.Unmarshal(obs.Data, &data) != nil {
		return empty, errors.New("missing HTTP evidence")
	}
	msg.Content = fmt.Sprintf("API 共 %d 次请求，%d 次 5xx。[%s]", data.API.Requests, data.API.Errors5xx, obs.ID)
	return agent.CompletionResponse{Message: msg, FinishReason: agent.FinishReasonStop}, nil
}
