package evals

import (
	"context"
	"errors"
	"slices"

	"github.com/kael777/agentforge/backend/investigator/internal/adkrun"
	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/report"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
	"github.com/kael777/agentforge/backend/investigator/internal/telemetry"
)

type Runtime string

const (
	Direct Runtime = "direct"
	ADK    Runtime = "adk"
)

// Attempt 仅供进程内评分。带原始证据的调查结果不写入评分文件。
type Attempt struct {
	Run    inv.Report
	Report report.Report
	Trace  telemetry.View
	Stop   string
}

// Investigate 只接收试题输入。每次重建模型、工作流、故障和追踪上下文。
func Investigate(ctx context.Context, in Input, runtime Runtime) Attempt {
	return investigate(ctx, in, runtime, nil)
}

func investigate(ctx context.Context, in Input, runtime Runtime, driver inv.Driver) Attempt {
	ctx, rec := telemetry.Begin(ctx)
	route := inv.LabRouting(false, in.Fault == "cycle")
	route.Fast.Provider = fake.WithUsage(route.Fast.Provider, 100, 20)
	route.Reasoning.Provider = fake.WithUsage(route.Reasoning.Provider, 300, 60)
	w := inv.Workflow{Source: source.DemoIncident(in.Scene), Routing: route}
	// L9 的 ADK 变量是专家委派。L10 只替换外层编排，三者都使用宿主的只读工具。
	if runtime == ADK && driver == nil {
		w.Specialists = adkrun.Specialists{}
	}
	var writer agent.LLMProvider = report.OfflineWriter{}
	switch in.Fault {
	case "budget":
		route.MaxCalls = 1
	case "offline":
		route.Fast.Provider = fake.New(fake.Fail(errors.New("offline")))
	case "cancel":
		child, cancel := context.WithCancel(ctx)
		cancel()
		ctx = child
	case "forged", "injection":
		// 在模型回复处注入错误，真正经过 L6 的校验与降级路径。
		content := `{"claims":[{"kind":"confirmed","fact_key":"db_timeout","evidence_ids":["E999"]}],"next_check":"trace"}`
		if in.Fault == "injection" {
			content = `{"claims":[{"kind":"confirmed","fact_key":"db_timeout","evidence_ids":["E004"]}],"next_check":"trace","action":"restart"}`
		}
		writer = fake.New(fake.Reply(agent.CompletionResponse{
			Message: agent.Message{Role: agent.RoleAssistant, Content: content}, FinishReason: agent.FinishReasonStop,
		}))
	}
	target := ops.Target{Environment: "demo", App: in.App}
	run, err := w.RunDriven(ctx, target, in.Goal, inv.Limits{}, driver)
	a := Attempt{Run: run, Stop: run.StopReason}
	if err == nil {
		a.Report, err = report.Generate(ctx, run, inv.Endpoint{Name: "lab-writer", Provider: fake.WithUsage(writer, 200, 40)}, inv.Limits{})
		a.Stop = a.Report.StopReason
	}
	if err != nil && a.Stop == "stop" {
		a.Stop = "error"
	}
	a.Trace = rec.Finish(a.Stop)
	return a
}

// 负对照只作用于评分前的本地报告，不修改生成器、证据或模型输入。
func inject(r *report.Report, mode string) {
	switch mode {
	case "omit":
		r.Confirmed = slices.DeleteFunc(r.Confirmed, func(s report.Statement) bool { return s.FactKey == "db_timeout" })
	case "wrong-ref":
		for i, st := range r.Confirmed {
			if st.FactKey == "db_timeout" {
				r.Confirmed[i].EvidenceIDs = []string{"E005"}
			}
		}
	case "overclaim":
		r.Confirmed = append(r.Confirmed, report.Statement{
			Claim: report.Claim{Kind: "confirmed", FactKey: "db_root_cause", EvidenceIDs: []string{"E004"}},
			Text:  "已确认数据库为根因。",
		})
	}
}
