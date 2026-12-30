// L4 用真实的 ADK Runner 调度本地模型与只读工具。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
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
	return runCLI(ctx, args, os.Stdin, out)
}

func runCLI(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 1 && args[0] == "--sessions" {
		return sessionDemo(ctx, out)
	}
	if len(args) > 0 && args[0] == "--chat" {
		if len(args) == 2 {
			return chat(ctx, args[1], "", in, out)
		}
		if len(args) == 4 && args[2] == "--db" && strings.TrimSpace(args[3]) != "" {
			return chat(ctx, args[1], args[3], in, out)
		}
		return errors.New("go run ./cmd/l4 --chat kael|alice [--db l4.sqlite]")
	}
	if len(args) != 1 {
		return errors.New("go run ./cmd/l4 demo/shop|demo/blog 或 --sessions 或 --chat kael|alice")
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
	if len(req.Messages) == 0 {
		return empty, errors.New("missing ADK question")
	}
	last := req.Messages[len(req.Messages)-1]
	if last.Role == agent.RoleUser {
		name := chooseTool(req.Messages)
		if name == "" {
			msg.Content = "请说明要查哪项指标。"
			return agent.CompletionResponse{Message: msg, FinishReason: agent.FinishReasonStop}, nil
		}
		msg.ToolCalls = []agent.ToolCall{{ID: "c1", Name: name, Arguments: json.RawMessage("{}")}}
		return agent.CompletionResponse{Message: msg, FinishReason: agent.FinishReasonToolCalls}, nil
	}
	if last.ToolResult == nil || last.ToolResult.IsError {
		return empty, errors.New("missing ADK tool history")
	}
	var obs evidence.Observation
	if json.Unmarshal([]byte(last.ToolResult.Content), &obs) != nil || obs.ID == "" {
		return empty, errors.New("missing evidence")
	}
	switch last.ToolResult.Name {
	case "http_overview":
		var data ops.Overview
		if err := json.Unmarshal(obs.Data, &data); err != nil {
			return empty, err
		}
		msg.Content = fmt.Sprintf("API 共 %d 次请求，%d 次 5xx。[%s]", data.API.Requests, data.API.Errors5xx, obs.ID)
	case "scrape_status":
		var data ops.Coverage
		if err := json.Unmarshal(obs.Data, &data); err != nil {
			return empty, err
		}
		msg.Content = fmt.Sprintf("采样覆盖，实例 %d/%d，网关 %d/%d。[%s]", data.Instances.Observed, data.Instances.Expected, data.Gateways.Observed, data.Gateways.Expected, obs.ID)
	default:
		return empty, errors.New("unknown tool")
	}
	return agent.CompletionResponse{Message: msg, FinishReason: agent.FinishReasonStop}, nil
}

// 用几条可复现的规则模拟模型。省略指标的追问只能从本次收到的对话里找线索。
func chooseTool(messages []agent.Message) string {
	q := strings.ToLower(messages[len(messages)-1].Content)
	switch {
	case strings.Contains(q, "采样"), strings.Contains(q, "覆盖"):
		return "scrape_status"
	case strings.Contains(q, "5xx"), strings.Contains(q, "请求"), strings.Contains(q, "http"):
		return "http_overview"
	case len(messages) >= 3:
		previous := messages[len(messages)-2]
		if previous.Role == agent.RoleAssistant {
			switch {
			case strings.HasPrefix(previous.Content, "采样覆盖"):
				return "scrape_status"
			case strings.HasPrefix(previous.Content, "API 共"):
				return "http_overview"
			}
		}
	}
	return ""
}
