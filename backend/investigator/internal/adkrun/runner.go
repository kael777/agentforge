// Package adkrun 用 Google ADK Go 调度同一组只读工具，示范单 Agent、非流式调查。
package adkrun

import (
	"context"
	"errors"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/genai"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/investigation"
)

type Runner struct {
	Model     agent.LLMProvider
	ModelName string
	Reader    investigation.MetricsReader
	OnEvent   func(*session.Event)
}

// assemble 是本课的重点。Agent 绑定模型和工具，Runner 管理会话与调用。
func assemble(llm model.LLM, registered []tool.Tool) (*runner.Runner, error) {
	root, err := llmagent.New(llmagent.Config{
		Name:  "investigator",
		Model: llm,
		Tools: registered,
	})
	if err != nil {
		return nil, err
	}
	return runner.New(runner.Config{
		AppName:           "agentforge",
		Agent:             root,
		SessionService:    session.InMemoryService(),
		AutoCreateSession: true,
	})
}

func (r *Runner) Run(ctx context.Context, req investigation.Request) (investigation.Result, error) {
	return r.run(ctx, req, assemble)
}

type builder func(model.LLM, []tool.Tool) (*runner.Runner, error)

func (r *Runner) run(ctx context.Context, req investigation.Request, build builder) (investigation.Result, error) {
	host := investigation.Runner{Model: r.Model, ModelName: r.ModelName, Reader: r.Reader}
	return host.RunWith(ctx, req, func(ctx context.Context, s *investigation.Session) (string, error) {
		// ADK 可能将工具错误包装成供模型继续处理的事件。宿主的终止原因必须保留。
		ctx, stop := context.WithCancelCause(ctx)
		defer stop(nil)
		registered, err := register(s, stop)
		if err != nil {
			return "", err
		}
		runtime, err := build(&bridge{name: r.ModelName, session: s}, registered)
		if err != nil {
			return "", err
		}

		question := genai.NewContentFromText(req.Question, genai.RoleUser)
		// 这里遍历事件。申请工具和再次调用模型都由 ADK 完成。
		for ev, err := range runtime.Run(ctx, "learner", "demo", question, adkagent.RunConfig{}) {
			if cause := context.Cause(ctx); cause != nil {
				return "", cause
			}
			if err != nil {
				return "", err
			}
			if ev == nil {
				continue
			}
			if ev.ErrorCode != "" {
				return "", errors.New("ADK returned an error event")
			}
			if r.OnEvent != nil {
				r.OnEvent(ev)
			}
			if ev.IsFinalResponse() && ev.Content != nil {
				for _, part := range ev.Content.Parts {
					if part != nil && !part.Thought && part.Text != "" {
						return part.Text, nil
					}
				}
			}
		}
		if cause := context.Cause(ctx); cause != nil {
			return "", cause
		}
		return "", errors.New("ADK ended without an answer")
	})
}
