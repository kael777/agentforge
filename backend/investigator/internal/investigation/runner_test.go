package investigation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
	"github.com/kael777/agentforge/backend/investigator/internal/telemetry"
)

type measurements struct {
	errors5xx, reads, scrapes int
	failure                   error
}

func (m *measurements) Overview(_ context.Context, scope ops.Scope) (ops.Overview, error) {
	m.reads++
	return ops.Overview{Scope: scope, API: ops.Counts{Requests: 200, Errors5xx: m.errors5xx}}, m.failure
}
func (m *measurements) Scrape(_ context.Context, scope ops.Scope) (ops.Coverage, error) {
	m.scrapes++
	return ops.Coverage{Scope: scope}, m.failure
}

func example(t *testing.T) Request {
	t.Helper()
	reader := source.Metrics{Sites: source.Fixture{}}
	scope, err := reader.Bind(t.Context(), ops.Target{Environment: "demo", App: "shop"}, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return Request{Question: "有 5xx 吗？如果有，再查采样覆盖。", Scope: scope}
}

func ask(id, name string) agent.CompletionResponse {
	call := agent.ToolCall{ID: id, Name: name, Arguments: json.RawMessage("{}")}
	return agent.CompletionResponse{FinishReason: agent.FinishReasonToolCalls, Message: agent.Message{Role: agent.RoleAssistant, ToolCalls: []agent.ToolCall{call}}}
}
func answer(text string) agent.CompletionResponse {
	return agent.CompletionResponse{FinishReason: agent.FinishReasonStop, Message: agent.Message{Role: agent.RoleAssistant, Content: text}}
}

type modelFunc func(context.Context, agent.CompletionRequest) (agent.CompletionResponse, error)

func (f modelFunc) Complete(ctx context.Context, req agent.CompletionRequest) (agent.CompletionResponse, error) {
	return f(ctx, req)
}

// 不给模型传入样本名、计数或读取器。唯一的分支条件在上一条 tool 消息里。
func TestBranchOnObservation(t *testing.T) {
	req := example(t)
	model := modelFunc(func(_ context.Context, r agent.CompletionRequest) (agent.CompletionResponse, error) {
		msgs := r.Messages
		if msgs[0].Content != req.Question || r.MaxOutputTokens != 1024 {
			t.Fatal(r)
		}
		if len(msgs) == 1 {
			return ask("c1", "http_overview"), nil
		}
		if len(msgs) != 3 && len(msgs) != 5 {
			t.Fatal(msgs)
		}
		last := msgs[len(msgs)-1]
		if last.Role != agent.RoleTool || last.ToolResult == nil || !msgs[len(msgs)-2].MatchesToolResult(*last.ToolResult) {
			t.Fatal(msgs)
		}
		if last.ToolResult.Name == "scrape_status" {
			if len(msgs) != 5 || msgs[2].ToolResult.ToolCallID != "c1" || !strings.Contains(last.ToolResult.Content, "E002") {
				t.Fatal(msgs)
			}
			return answer("已查覆盖 [E002]"), nil
		}
		var data struct {
			ID   string `json:"evidence_id"`
			Data ops.Overview
		}
		if json.Unmarshal([]byte(last.ToolResult.Content), &data) != nil || data.ID != "E001" || data.Data.API.Requests != 200 {
			t.Fatal(last)
		}
		if data.Data.API.Errors5xx > 0 {
			return ask("c2", "scrape_status"), nil
		}
		return answer("观测到 0 次 [E001]"), nil
	})
	for _, tc := range []struct {
		errors5xx, extra int
		want             string
	}{{0, 0, "观测到 0 次 [E001]"}, {5, 1, "已查覆盖 [E002]"}} {
		reader := &measurements{errors5xx: tc.errors5xx}
		r := Runner{Model: model, ModelName: "offline", Reader: reader}
		got, err := r.Run(t.Context(), req)
		if err != nil || got.Proposal != tc.want || got.StopReason != "stop" || got.Usage.ModelCalls != 2+tc.extra || got.Usage.ToolCalls != 1+tc.extra || len(got.Evidence) != 1+tc.extra || reader.reads != 1 || reader.scrapes != tc.extra {
			t.Fatalf("5xx=%d got=%+v reader=%+v err=%v", tc.errors5xx, got, reader, err)
		}
	}
}

func scripted(replies ...agent.CompletionResponse) (*Runner, *fake.Provider, *measurements) {
	var script []fake.ScriptedResult
	for _, reply := range replies {
		script = append(script, fake.Reply(reply))
	}
	model, reader := fake.New(script...), new(measurements)
	return &Runner{Model: model, ModelName: "fake", Reader: reader}, model, reader
}

func TestFinalTurnCannotCallTools(t *testing.T) {
	var script []agent.CompletionResponse
	for i := 0; i < 7; i++ {
		tool := []string{"http_overview", "scrape_status"}[i%2]
		script = append(script, ask(fmt.Sprint(i), tool))
	}
	r, m, reader := scripted(script...)
	got, err := r.Run(t.Context(), example(t))
	requests := m.Requests()
	if err == nil || got.StopReason != "limit" || got.Usage.ModelCalls != 6 || got.Usage.ToolCalls != 5 || len(requests) != 6 || m.Remaining() != 1 ||
		len(requests[4].Tools) != 2 || len(requests[5].Tools) != 0 || reader.reads != 1 || reader.scrapes != 1 {
		t.Fatalf("got=%+v turns=%d reads=%+v err=%v", got, len(requests), reader, err)
	}
}

func TestRepeatedCallID(t *testing.T) {
	r, m, reader := scripted(ask("c1", "http_overview"), ask("c1", "scrape_status"), answer("不应执行"))
	got, err := r.Run(t.Context(), example(t))
	if err == nil || got.StopReason != "repeated_id" || reader.reads != 1 || reader.scrapes != 0 || m.Remaining() != 1 || len(got.Evidence) != 1 || got.Usage.CacheHits != 0 {
		t.Fatal(got, err)
	}
}

func TestQueryStreakResetsWithoutLosingCache(t *testing.T) {
	r, _, reader := scripted(
		ask("c1", "http_overview"), ask("c2", "http_overview"),
		ask("c3", "scrape_status"),
		ask("c4", "http_overview"), ask("c5", "http_overview"),
		answer("完成"),
	)
	got, err := r.Run(t.Context(), example(t))
	if err != nil || got.StopReason != "stop" || got.Usage.CacheHits != 3 || got.Usage.ToolCalls != 5 ||
		reader.reads != 1 || reader.scrapes != 1 || len(got.Evidence) != 2 {
		t.Fatal(got, err)
	}
}

func TestTraceCountsRegistryCallsOnly(t *testing.T) {
	ctx, recorder := telemetry.Begin(t.Context())
	runner, _, _ := scripted(ask("a", "http_overview"), ask("b", "http_overview"), ask("c", "http_overview"))
	result, err := runner.Run(ctx, example(t))
	view := recorder.Finish(result.StopReason)
	if err == nil || result.Usage.CacheHits != 1 || view.Spans[0].Outcome != "repeated_query" {
		t.Fatal(err, result, view)
	}
	var loop, tool telemetry.Span
	for _, span := range view.Spans {
		switch span.Op {
		case "loop":
			loop = span
		case "tool":
			if tool.ID != "" {
				t.Fatal("cache hit or blocked query counted as tool execution")
			}
			tool = span
		}
	}
	if loop.Outcome != "repeated_query" || tool.Name != "http_overview" || tool.ParentID != loop.ID || tool.Outcome != "stop" {
		t.Fatal(view)
	}
}

func TestRepeatedQuery(t *testing.T) {
	again := ask("c2", "http_overview")
	again.Message.ToolCalls[0].Arguments = json.RawMessage(" {  } ")
	r, m, reader := scripted(ask("c1", "http_overview"), again, ask("c3", "http_overview"), answer("不应执行"))
	got, err := r.Run(t.Context(), example(t))
	if err == nil || got.StopReason != "repeated_query" || reader.reads != 1 || m.Remaining() != 1 || len(got.Evidence) != 1 {
		t.Fatal(got, err)
	}
	history := m.Requests()[2].Messages
	if len(history) != 5 || history[4].ToolResult.ToolCallID != "c2" || history[4].ToolResult.Content != history[2].ToolResult.Content {
		t.Fatal(history)
	}
}

func TestCancelKeepsEvidence(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	model := modelFunc(func(_ context.Context, req agent.CompletionRequest) (agent.CompletionResponse, error) {
		if len(req.Messages) == 1 {
			return ask("c1", "http_overview"), nil
		}
		cancel()
		return ask("c2", "scrape_status"), nil
	})
	reader := new(measurements)
	r := Runner{Model: model, ModelName: "offline", Reader: reader}
	got, err := r.Run(ctx, example(t))
	if !errors.Is(err, context.Canceled) || got.StopReason != "cancelled" || len(got.Evidence) != 1 || reader.scrapes != 0 || got.Usage.ModelCalls != 2 {
		t.Fatal(got, err)
	}
	got, err = r.Run(ctx, example(t))
	if !errors.Is(err, context.Canceled) || got.Usage.ModelCalls != 0 || len(got.Evidence) != 0 {
		t.Fatal(got, err)
	}
}

func TestDeadlineKeepsEvidence(t *testing.T) {
	req := example(t)
	req.Limits.ModelTimeout = 50 * time.Millisecond
	model := modelFunc(func(ctx context.Context, req agent.CompletionRequest) (agent.CompletionResponse, error) {
		if len(req.Messages) == 1 {
			return ask("c1", "http_overview"), nil
		}
		<-ctx.Done()
		return answer("太晚了"), nil
	})
	r := Runner{Model: model, ModelName: "offline", Reader: new(measurements)}
	got, err := r.Run(t.Context(), req)
	if !errors.Is(err, context.DeadlineExceeded) || got.StopReason != "deadline" || len(got.Evidence) != 1 || got.Proposal != "" {
		t.Fatal(got, err)
	}
}
