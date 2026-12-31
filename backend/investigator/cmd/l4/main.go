// L4 用真实的 ADK Runner 调度本地模型与只读工具。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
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
	"github.com/kael777/agentforge/backend/investigator/internal/memory"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
	"github.com/kael777/agentforge/backend/investigator/internal/vectorstore"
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
	if len(args) == 2 && args[0] == "--watch-index" {
		return runIndexWorker(ctx, args[1], out)
	}
	if len(args) == 1 && args[0] == "--sessions" {
		return sessionDemo(ctx, out)
	}
	if len(args) > 0 && args[0] == "--chat" {
		if len(args) < 2 {
			return errors.New("请指定课堂角色 kael 或 alice")
		}
		return runChat(ctx, args[1], args[2:], in, out)
	}
	if len(args) != 1 {
		return errors.New("go run ./cmd/l4 demo/shop|demo/blog 或 --sessions、--chat kael|alice、--watch-index l4.sqlite")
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

func runChat(ctx context.Context, user string, args []string, in io.Reader, out io.Writer) error {
	flags := flag.NewFlagSet("chat", flag.ContinueOnError)
	flags.SetOutput(out)
	path := flags.String("db", "", "本机会话文件")
	pg := flags.Bool("pg", false, "启用 L4.8 本机向量索引")
	python := flags.String("minilm", "", "使用缓存的 MiniLM 模型，指定 Python 路径")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || len(args) > 0 && strings.TrimSpace(*path) == "" {
		return errors.New("go run ./cmd/l4 --chat kael|alice [--db l4.sqlite [--pg] [--minilm Python路径]]")
	}
	var opts []adkrun.TaskOption
	if *python != "" {
		embed, err := memory.NewMiniLM(*python, "")
		if err != nil {
			return err
		}
		opts = append(opts, adkrun.WithEmbedder(embed))
		fmt.Fprintln(out, "本机 MiniLM · 384 维 · 仅检索相同模型空间")
	}
	if *pg {
		db, err := vectorstore.LabPool(ctx, "lessons/pgvector/lab.password")
		if err != nil {
			return err
		}
		defer db.Close()
		opts = append(opts, adkrun.WithProjection(db))
		fmt.Fprintln(out, "本机索引 · /index 查看待办 · /sync 投递一批 · /rebuild 重新排队。操作范围为整个 SQLite 文件。")
		fmt.Fprintln(out, "本机维护 · /dead 查看死信 · /retry ID 版本号 · /check 只读对账 · /repair 差异排队")
		fmt.Fprintln(out, "当前用户模型迁移 · /stage 分批编码 · /activate 完整切换")
	}
	return chat(ctx, user, *path, in, out, opts...)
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
		// 模拟模型和真实模型都只能从本次请求看见任务背景。
		var task adkrun.TaskContext
		if len(req.Messages) >= 3 && req.Messages[0].Role == agent.RoleSystem && req.Messages[1].Role == agent.RoleUser {
			if err := json.Unmarshal([]byte(req.Messages[1].Content), &task); err != nil {
				return empty, err
			}
		}
		if answer := recall(last.Content, task); answer != "" {
			msg.Content = answer
			return agent.CompletionResponse{Message: msg, FinishReason: agent.FinishReasonStop}, nil
		}
		name := chooseTool(req.Messages)
		if name == "" && len(task.Observations) > 0 && (strings.Contains(last.Content, "现在") || strings.Contains(last.Content, "再查")) {
			name = task.Observations[len(task.Observations)-1].Tool
		}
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
	_, summary, err := obs.MetricSummary(last.ToolResult.Name)
	if err != nil {
		return empty, err
	}
	msg.Content = fmt.Sprintf("%s。[%s]", summary, obs.ID)
	return agent.CompletionResponse{Message: msg, FinishReason: agent.FinishReasonStop}, nil
}

// 回顾历史时明确显示来源。询问当前状态时走下面的工具选择路径。
func recall(question string, task adkrun.TaskContext) string {
	question = strings.TrimSpace(question)
	if strings.HasPrefix(question, "假设：") || strings.HasPrefix(question, "假设:") {
		return "这是一条待验证的假设，仍需证据。"
	}
	// 只允许历史回顾使用检索资料作答，查询当前状态继续走工具路径。
	if (strings.Contains(question, "历史") || strings.Contains(question, "以前")) &&
		!strings.Contains(question, "现在") && !strings.Contains(question, "当前") && !strings.Contains(question, "再查") {
		if len(task.Memories) == 0 {
			return "未找到相关历史观测。"
		}
		lines := []string{"以下是其他任务的历史观测，当前状态需要重新检查。"}
		for _, hit := range task.Memories {
			lines = append(lines, describeHit(hit))
		}
		return strings.Join(lines, "\n")
	}
	switch strings.TrimRight(question, "？?。") {
	case "我们最开始想验证什么", "最初的目标是什么", "任务目标是什么":
		if task.Goal == "" {
			return "没有可回顾的初始目标。"
		}
		return fmt.Sprintf("第 %d 问的目标是%s", task.GoalTurn, task.Goal)
	case "上次查到什么", "上次的结果是什么":
		if len(task.Observations) == 0 {
			return "没有可回顾的历史观测。"
		}
		var lines []string
		for _, obs := range task.Observations {
			lines = append(lines, fmt.Sprintf("历史观测 · 第 %d 问 · %s · %s · 截至 %s，%s。", obs.Turn, obs.Tool, obs.EvidenceID, obs.EndUTC.Format(time.RFC3339), obs.Summary))
		}
		return strings.Join(lines, "\n")
	}
	return ""
}

// 用几条可复现的规则模拟模型。省略指标的追问只能从本次收到的对话里找线索。
func chooseTool(messages []agent.Message) string {
	q := strings.ToLower(messages[len(messages)-1].Content)
	switch {
	case strings.Contains(q, "采样"), strings.Contains(q, "覆盖"):
		return "scrape_status"
	case strings.Contains(q, "5xx"), strings.Contains(q, "请求"), strings.Contains(q, "http"), strings.Contains(q, "服务端报错"), strings.Contains(q, "服务器错误"):
		return "http_overview"
	case len(messages) >= 3:
		previous := messages[len(messages)-2]
		if previous.Role == agent.RoleAssistant {
			// 历史引用只提示应查哪项指标。“现在呢”仍发起新的工具调用。
			if strings.HasPrefix(previous.Content, "以下是其他任务的历史观测") &&
				(strings.Contains(q, "现在") || strings.Contains(q, "再查")) {
				http := strings.Contains(previous.Content, " · http_overview · ")
				scrape := strings.Contains(previous.Content, " · scrape_status · ")
				if http && !scrape {
					return "http_overview"
				}
				if scrape && !http {
					return "scrape_status"
				}
				return ""
			}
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
