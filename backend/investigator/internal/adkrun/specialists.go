package adkrun

import (
	"context"
	"encoding/json"
	"errors"
	"iter"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"

	"github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

// Specialists 采用真实 ADK 自定义 Agent 和本地规则。没有共享的 Runner、消息或凭据。
type Specialists struct{}

var errSpecialist = errors.New("invalid specialist request or response")

func (Specialists) Investigate(ctx context.Context, a investigation.Assignment, read investigation.ReadProbe) (investigation.Finding, error) {
	var answer investigation.Finding
	if a.ID == "" || read == nil {
		return answer, errSpecialist
	}
	worker, err := adkagent.New(adkagent.Config{
		Name: a.Role,
		Run: func(ic adkagent.InvocationContext) iter.Seq2[*session.Event, error] {
			return func(yield func(*session.Event, error) bool) {
				var task investigation.Assignment
				msg := ic.UserContent()
				if msg == nil || len(msg.Parts) != 1 || msg.Parts[0] == nil || json.Unmarshal([]byte(msg.Parts[0].Text), &task) != nil || task.Role != ic.Agent().Name() {
					yield(nil, errSpecialist)
					return
				}
				signal, err := investigate(task, read)
				if err != nil {
					yield(nil, err)
					return
				}
				body, err := json.Marshal(investigation.Finding{TaskID: task.ID, Signal: signal})
				if err != nil {
					yield(nil, err)
					return
				}
				event := session.NewEvent(ic, ic.InvocationID())
				event.Author = task.Role
				event.Content = genai.NewContentFromText(string(body), genai.RoleModel)
				yield(event, nil)
			}
		},
	})
	if err != nil {
		return answer, err
	}
	// 每份委派单独创建会话。即使角色和业务目标相同，也没有旧事件可自动注入。
	runtime, err := runner.New(runner.Config{AppName: appName, Agent: worker, SessionService: session.InMemoryService(), AutoCreateSession: true})
	if err != nil {
		return answer, err
	}
	body, err := json.Marshal(a)
	if err != nil {
		return answer, err
	}
	input := genai.NewContentFromText(string(body), genai.RoleUser)
	for ev, err := range runtime.Run(ctx, "supervisor", a.ID, input, adkagent.RunConfig{}) {
		if err != nil {
			return answer, err
		}
		if ev == nil || ev.ErrorCode != "" {
			return answer, errSpecialist
		}
		if !ev.IsFinalResponse() {
			continue
		}
		if ev.Author != a.Role || ev.Content == nil || len(ev.Content.Parts) != 1 || ev.Content.Parts[0] == nil || ev.Content.Parts[0].Thought || answer.TaskID != "" ||
			json.Unmarshal([]byte(ev.Content.Parts[0].Text), &answer) != nil || answer.TaskID != a.ID || answer.Signal == "" {
			return investigation.Finding{}, errSpecialist
		}
	}
	if ctx.Err() != nil {
		return investigation.Finding{}, ctx.Err()
	}
	if answer.TaskID == "" {
		return answer, errSpecialist
	}
	return answer, nil
}

func measurement[T any](read investigation.ReadProbe, tool, filter string) (T, error) {
	var value T
	raw, err := read(tool, filter)
	if err != nil {
		return value, err
	}
	err = json.Unmarshal(raw, &value)
	return value, err
}

// 专家按自己的任务选择查询，只回答领域问题。宿主独立检查实际读数和回复是否一致。
func investigate(a investigation.Assignment, read investigation.ReadProbe) (string, error) {
	switch a.Role {
	case "monitor":
		if a.Objective != "coverage" {
			return "", errSpecialist
		}
		c, err := measurement[ops.Coverage](read, "scrape_status", "")
		if err != nil {
			return "", err
		}
		if c.Instances.Observed != c.Instances.Expected || c.Gateways.Observed != c.Gateways.Expected {
			return "gap", nil
		}
		return "complete", nil
	case "gateway":
		return gateway(a, read)
	case "application":
		filter := "timeout"
		if a.Objective == "limits" {
			filter = "rate_limit"
		} else if a.Objective != "timeouts" {
			return "", errSpecialist
		}
		events, err := measurement[ops.Signals](read, "error_signals", filter)
		if err != nil {
			return "", err
		}
		switch {
		case !events.Covered:
			return "missing", nil
		case events.RateLimits > 0:
			return "rate", nil
		case events.Timeouts > 0:
			return "timeout", nil
		default:
			return "none", nil
		}
	case "database":
		if a.Objective != "waits" {
			return "", errSpecialist
		}
		pool, err := measurement[ops.Pool](read, "db_pool", "")
		if err != nil {
			return "", err
		}
		if pool.Waits > pool.PreviousWaits {
			return "rising", nil
		}
		return "not_rising", nil
	case "backup":
		if a.Objective != "freshness" {
			return "", errSpecialist
		}
		status, err := measurement[ops.Backup](read, "backup_freshness", "")
		return status.State, err
	}
	return "", errSpecialist
}

func gateway(a investigation.Assignment, read investigation.ReadProbe) (string, error) {
	switch a.Objective {
	case "traffic":
		overview, err := measurement[ops.Overview](read, "http_overview", "")
		if err != nil {
			return "", err
		}
		switch {
		case overview.API.Requests == 0:
			return "idle", nil
		case overview.Trend == nil:
			return "missing", nil
		case overview.Trend.RateLimited == 0:
			return "traffic", nil
		case overview.API.Errors5xx > 0:
			return "mixed", nil
		default:
			return "rate", nil
		}
	case "login":
		class := "5xx"
		if a.Prior == "rate" {
			class = "429"
		} else if a.Prior != "traffic" {
			return "", errSpecialist
		}
		route, err := measurement[ops.LoginRoute](read, "route_breakdown", class)
		if err != nil {
			return "", err
		}
		switch {
		case route.Requests == 0:
			return "idle", nil
		case class == "429" && route.Errors > 0:
			return "rate", nil
		case route.Errors > 0 || route.P95MS > route.PreviousMS:
			return "degraded", nil
		default:
			return "quiet", nil
		}
	}
	return "", errSpecialist
}
