package adkrun

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
	"github.com/kael777/agentforge/backend/investigator/internal/investigation"
)

type summaryFunc func(context.Context, Summary, []SummaryTurn) (Summary, error)

func (f summaryFunc) Summarize(ctx context.Context, s Summary, d []SummaryTurn) (Summary, error) {
	return f(ctx, s, d)
}

func TestTokenBudgetGuards(t *testing.T) {
	_, req := fixture(t)
	builder := ContextBuilder{Scope: req.Scope}
	question := agent.Message{Role: agent.RoleUser, Content: "现在呢？"}
	history := []agent.Message{{Role: agent.RoleUser, Content: "查 5xx"}, {Role: agent.RoleAssistant, Content: strings.Repeat("长", 800)}, question}
	plan := summaryPlan{summaryState: summaryState{pending: []SummaryTurn{{Turn: 1}}}, settings: SummaryOptions{Budget: TokenBudget{Window: 4096, Margin: 256}}}
	got, err := plan.build(t.Context(), builder, history, nil)
	if err != nil || len(got) != 3 || got[2].Content != question.Content || plan.previous.Through != 1 {
		t.Fatal(err, plan.previous, len(got))
	}
	// 本轮工具消息不可拆分，连必要内容都放不下时必须报错。
	withTool := append(history, agent.Message{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{call("c1", "http_overview")}},
		agent.Message{Role: agent.RoleTool, ToolResult: &agent.ToolResult{ToolCallID: "c1", Name: "http_overview", Content: strings.Repeat("x", 4000)}})
	if _, err = plan.build(t.Context(), builder, withTool, nil); !errors.Is(err, ErrContextBudget) {
		t.Fatal(err)
	}
	if _, err = plan.build(t.Context(), builder, history, []agent.ToolDefinition{{Name: strings.Repeat("a", 3000)}}); !errors.Is(err, ErrContextBudget) {
		t.Fatal("遗漏工具声明", err)
	}
}

func TestTokenBudgetSoftLimit(t *testing.T) {
	_, req := fixture(t)
	b := ContextBuilder{Scope: req.Scope}
	history := []agent.Message{
		{Role: agent.RoleUser, Content: "一"}, {Role: agent.RoleAssistant, Content: strings.Repeat("长", 300)},
		{Role: agent.RoleUser, Content: "二"}, {Role: agent.RoleAssistant, Content: "短"},
		{Role: agent.RoleUser, Content: "三"},
	}
	msgs, err := b.Build(history)
	if err != nil {
		t.Fatal(err)
	}
	used, _, err := (TokenBudget{}).measure(msgs, nil, investigation.ModelOutputTokens)
	if err != nil {
		t.Fatal(err)
	}
	// 每个输入都能装下。恰好到 80% 时应开始压缩，比阈值少一个单位时保留原文。
	for _, extra := range []int{0, 1} {
		window := investigation.ModelOutputTokens + used*5/4 + extra
		plan := summaryPlan{summaryState: summaryState{pending: []SummaryTurn{{Turn: 1}, {Turn: 2}}}, settings: SummaryOptions{Budget: TokenBudget{Window: window}}}
		got, err := plan.build(t.Context(), b, history, nil)
		if err != nil || plan.previous.Through != 1-extra || len(got) != 5+2*extra {
			t.Fatal(extra, err, plan.previous, len(got))
		}
	}
}

func TestTokenBudgetStopsBeforeDispatch(t *testing.T) {
	reader, _ := fixture(t)
	model := fake.New(done("不应被调用"))
	tasks := NewTasks(model, "offline", reader, permit, WithSummary(SummaryOptions{Budget: TokenBudget{Window: investigation.ModelOutputTokens + 1}}))
	key := TaskKey{"kael", "tiny"}
	create(t, tasks, key, shop)
	if _, err := tasks.Ask(t.Context(), key, "查 5xx"); !errors.Is(err, ErrContextBudget) || len(model.Requests()) != 0 || reader.reads != 0 {
		t.Fatal(err, len(model.Requests()), reader.reads)
	}
}

func TestSummaryRejectsInvalidSource(t *testing.T) {
	_, req := fixture(t)
	for _, tc := range []struct {
		name, tool, metrics string
		valid               bool
	}{
		{"real_zero", "http_overview", `"api":{"requests":0,"errors_5xx":0}`, true},
		{"missing_count", "http_overview", `"api":{"requests":200}`, false},
		{"invalid_count", "http_overview", `"api":{"requests":1,"errors_5xx":5}`, false},
		{"wrong_kind", "scrape_status", `"api":{"requests":200,"errors_5xx":5}`, false},
		{"incomplete", "scrape_status", `"instances":{"observed":1,"expected":2},"gateways":{"observed":null,"expected":2}`, false},
		{"wrong_task", "http_overview", `"api":{"requests":200,"errors_5xx":5}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scope := req.Scope
			if tc.name == "wrong_task" {
				scope.Target = "demo/blog"
			}
			raw, err := json.Marshal(scope)
			if err != nil {
				t.Fatal(err)
			}
			result := `{"evidence_id":"E001","data":{"scope":` + string(raw) + "," + tc.metrics + "}}"
			row := conversationTurn{Tools: []toolExchange{{Name: tc.tool, Result: json.RawMessage(result)}}}
			got := row.summaryTurn(1, req.Scope)
			if (len(got.Facts) == 1) != tc.valid {
				t.Fatal(got)
			}
		})
	}
}

func TestSummaryEvidenceValidation(t *testing.T) {
	_, req := fixture(t)
	src := HistoricalObservation{Turn: 2, Tool: "http_overview", EvidenceID: "E001", StartUTC: req.Scope.StartUTC, EndUTC: req.Scope.EndUTC, Summary: "API 共 200 次请求，5 次 5xx"}
	for _, tc := range []struct {
		name   string
		change func(*Summary)
	}{
		{"wrong_number", func(s *Summary) { s.Facts[0].Summary = "API 共 200 次请求，50 次 5xx" }},
		{"wrong_turn", func(s *Summary) { s.Facts[0].Turn = 1 }},
		{"wrong_tool", func(s *Summary) { s.Facts[0].Tool = "scrape_status" }},
		{"wrong_time", func(s *Summary) { s.Facts[0].EndUTC = s.Facts[0].EndUTC.Add(time.Minute) }},
		{"unknown_id", func(s *Summary) { s.Facts[0].EvidenceID = "E404" }},
		{"inference", func(s *Summary) { s.Facts[0].Summary = "已确认内存泄漏" }},
		{"fake_hypothesis", func(s *Summary) { s.Hypotheses = []Hypothesis{{2, "可能是网络"}} }},
		{"skip_turn", func(s *Summary) { s.Through++ }},
		{"duplicate", func(s *Summary) { s.Facts = append(s.Facts, s.Facts[0]) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := summaryState{pending: []SummaryTurn{{Turn: 2, Facts: []HistoricalObservation{src}}}}
			propose := summaryFunc(func(ctx context.Context, old Summary, delta []SummaryTurn) (Summary, error) {
				draft := Summary{Through: 2, Facts: delta[0].Facts}
				tc.change(&draft)
				return draft, nil
			})
			if err := state.advance(t.Context(), propose, 1); !errors.Is(err, ErrInvalidSummary) || state.previous.Through != 0 || len(state.pending) != 1 || state.pending[0].Facts[0] != src {
				t.Fatal(err, state)
			}
		})
	}
}

func TestSummaryRetryAndExpiry(t *testing.T) {
	for _, mode := range []string{"memory", "sqlite"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			reader, _ := fixture(t)
			model := fake.New(ask(call("c1", "http_overview")), done("一"), done("二"), done("三"), done("四"), done("五"), done("七"), done("八"))
			var batches [][2]int
			observe := summaryFunc(func(ctx context.Context, prev Summary, delta []SummaryTurn) (Summary, error) {
				if len(delta) != 1 {
					return Summary{}, ErrInvalidSummary
				}
				batches = append(batches, [2]int{prev.Through, delta[0].Turn})
				if len(batches) == 1 {
					return Summary{}, context.Canceled
				}
				return (ExtractiveSummarizer{}).Summarize(ctx, prev, delta)
			})
			opt := WithSummary(SummaryOptions{Summarizer: observe})
			var tasks interface {
				lessonTasks
				Summary(context.Context, TaskKey) (Summary, error)
			}
			if mode == "sqlite" {
				db, err := OpenSQLiteTasks(ctx, filepath.Join(t.TempDir(), "retry.db"), model, "offline", reader, permit, opt)
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				tasks = db
			} else {
				tasks = NewTasks(model, "offline", reader, permit, opt)
			}
			key := TaskKey{"kael", "incident"}
			if err := tasks.Create(ctx, key, shop, 15*time.Minute); err != nil {
				t.Fatal(err)
			}
			for i, q := range []string{"查 5xx", "假设：缓存过期", "三", "四", "五", "中断", "重试", "八"} {
				_, err := tasks.Ask(ctx, key, q)
				if i == 5 {
					if !errors.Is(err, context.Canceled) || len(model.Requests()) != 6 {
						t.Fatal("摘要失败后不应调用主模型", err)
					}
					if s, err := tasks.Summary(ctx, key); err != nil || s.Through != 0 {
						t.Fatal("失败的摘要被提交", s, err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
			}
			if !slices.Equal(batches, [][2]int{{0, 1}, {0, 1}, {1, 2}}) {
				t.Fatal("应重试未提交的问次，随后只处理增量", batches)
			}
			s, err := tasks.Summary(ctx, key)
			if err != nil || s.Through != 2 || len(s.Facts) != 1 || len(s.Hypotheses) != 1 {
				t.Fatal(s, err)
			}
			other := TaskKey{"alice", key.TaskID}
			if err := tasks.Create(ctx, other, blog, 15*time.Minute); err != nil {
				t.Fatal(err)
			}
			if empty, err := tasks.Summary(ctx, other); err != nil || empty.Through != 0 || len(empty.Facts)+len(empty.Hypotheses) != 0 {
				t.Fatal("同名任务串线", empty, err)
			}
			if db, ok := tasks.(*SQLiteTasks); ok {
				if _, err := db.db.ExecContext(ctx, "UPDATE af_turns SET created_at=0 WHERE turn=1"); err != nil {
					t.Fatal(err)
				}
				if s, err := tasks.Summary(ctx, key); err != nil || len(s.Facts) != 0 || len(s.Hypotheses) != 1 || s.Through != 2 {
					t.Fatal("过期的事实仍然存在或误删其他内容", s, err)
				}
			}
		})
	}
}

// 1、2 问都移出窗口后，能否同时看到旧证据、明确标记的假设和最新四轮？
func TestIncrementalSummary(t *testing.T) {
	for _, mode := range []string{"memory", "sqlite"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			reader, _ := fixture(t)
			m := fake.New(ask(call("c1", "http_overview")), done("猜测：是版本问题，50 次错误"),
				done("不确定"), done("三"), done("四"), done("五"), done("六"), done("七"))
			file := filepath.Join(t.TempDir(), "lesson.sqlite")
			var tasks lessonTasks
			if mode == "sqlite" {
				tasks = openTasks(t, file, m, reader)
			} else {
				tasks = NewTasks(m, "offline", reader, permit)
			}
			key := TaskKey{"kael", "incident"}
			if err := tasks.Create(ctx, key, shop, 15*time.Minute); err != nil {
				t.Fatal(err)
			}
			for i, q := range []string{"查 5xx", "假设：昨晚发布引起了异常", "问题3", "问题4", "问题5", "问题6", "问题7"} {
				if mode == "sqlite" && i == 6 {
					if err := tasks.(*SQLiteTasks).Close(); err != nil {
						t.Fatal(err)
					}
					tasks = openTasks(t, file, m, reader)
				}
				got, err := tasks.Ask(ctx, key, q)
				if err != nil {
					t.Fatal(err)
				}
				if i > 0 && len(got.Evidence) > 0 {
					t.Fatal("历史摘要变成新证据")
				}
			}
			calls := m.Requests()
			if len(calls) != 8 || reader.reads != 1 {
				t.Fatal("不应重放历史调查")
			}
			for i := 5; i <= 7; i++ {
				body, history := modelInput(t, calls[i])
				if i == 5 {
					if body.Summary != nil {
						t.Fatal("未超预算且未滑出时不需要摘要")
					}
					continue
				}
				s := body.Summary
				if s == nil || s.Through != i-5 || len(s.Facts) != 1 || s.Facts[0].Turn != 1 || s.Facts[0].EvidenceID != "E001" || !strings.Contains(s.Facts[0].Summary, "5 次 5xx") {
					t.Fatalf("第 %d 问缺少已核验事实或进度错误，背景为 %s", i, calls[i].Messages[1].Content)
				}
				if i == 7 && (len(s.Hypotheses) != 1 || s.Hypotheses[0].Turn != 2 || s.Hypotheses[0].Text != "昨晚发布引起了异常" || len(history) != 9 || history[0].Content != "问题3") {
					t.Fatal(s)
				}
			}
		})
	}
}
