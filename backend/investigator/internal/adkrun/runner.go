// Package adkrun 用 Google ADK Go 调度同一组只读工具，示范单 Agent、非流式调查。
package adkrun

import (
	"context"
	"errors"
	"fmt"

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
	plan      *summaryPlan
}

const appName = "agentforge"

// 每次提问重新绑定模型和工具。跨提问复用的是会话服务。
func assemble(sessions session.Service, autoCreate bool) builder {
	return func(llm model.LLM, registered []tool.Tool) (*runner.Runner, error) {
		root, err := llmagent.New(llmagent.Config{
			Name:  "investigator",
			Model: llm,
			Tools: registered,
		})
		if err != nil {
			return nil, err
		}
		return runner.New(runner.Config{
			AppName:           appName,
			Agent:             root,
			SessionService:    sessions,
			AutoCreateSession: autoCreate,
		})
	}
}

func (r *Runner) Run(ctx context.Context, req investigation.Request) (investigation.Result, error) {
	return r.run(ctx, req, assemble(session.InMemoryService(), true))
}

type builder func(model.LLM, []tool.Tool) (*runner.Runner, error)

func (r *Runner) run(ctx context.Context, req investigation.Request, build builder) (investigation.Result, error) {
	return r.invoke(ctx, req, build, TaskKey{UserID: "learner", TaskID: "demo"}, 0, TaskContext{})
}

func (r *Runner) invoke(ctx context.Context, req investigation.Request, build builder, key TaskKey, turn int, task TaskContext) (investigation.Result, error) {
	host := investigation.Runner{Model: r.Model, ModelName: r.ModelName, Reader: r.Reader}
	return host.RunWith(ctx, req, func(ctx context.Context, s *investigation.Session) (string, error) {
		// ADK 可能将工具错误包装成供模型继续处理的事件。宿主的终止原因必须保留。
		ctx, stop := context.WithCancelCause(ctx)
		defer stop(nil)
		registered, err := register(s, stop)
		if err != nil {
			return "", err
		}
		llm := &bridge{name: r.ModelName, session: s, stop: stop}
		var opts []runner.RunOption
		if turn > 0 {
			llm.plan = r.plan
			if m, ok := llm.plan.settings.Summarizer.(interface {
				withSession(*investigation.Session) Summarizer
			}); ok {
				llm.plan.settings.Summarizer = m.withSession(s)
			}
			llm.builder = &ContextBuilder{Scope: req.Scope, Task: task}
			// 模型可能每个问题都从 c1 开始编号。ADK 在整条会话中匹配 ID。
			llm.prefix = fmt.Sprintf("t%d-", turn)
			opts = append(opts, runner.WithStateDelta(map[string]any{"turns": turn}))
		}
		runtime, err := build(llm, registered)
		if err != nil {
			return "", err
		}

		question := genai.NewContentFromText(req.Question, genai.RoleUser)
		// 这里遍历事件。申请工具和再次调用模型都由 ADK 完成。
		for ev, err := range runtime.Run(ctx, key.UserID, key.TaskID, question, adkagent.RunConfig{}, opts...) {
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
