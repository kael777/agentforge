package adkrun

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
	"github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

type countedReader struct {
	source.Metrics
	reads int
}

func (r *countedReader) Overview(ctx context.Context, scope ops.Scope) (ops.Overview, error) {
	r.reads++
	return r.Metrics.Overview(ctx, scope)
}

func (r *countedReader) Scrape(ctx context.Context, scope ops.Scope) (ops.Coverage, error) {
	r.reads++
	return r.Metrics.Scrape(ctx, scope)
}

func fixture(t *testing.T) (*countedReader, investigation.Request) {
	t.Helper()
	r := &countedReader{Metrics: source.Metrics{Sites: source.Fixture{}}}
	scope, err := r.Bind(t.Context(), ops.Target{Environment: "demo", App: "shop"}, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return r, investigation.Request{Question: "查看商城 API 的 5xx 和采样覆盖", Scope: scope}
}

func call(id, name string) agent.ToolCall {
	return agent.ToolCall{ID: id, Name: name, Arguments: json.RawMessage("{}")}
}
func ask(calls ...agent.ToolCall) fake.ScriptedResult {
	return fake.Reply(agent.CompletionResponse{FinishReason: agent.FinishReasonToolCalls,
		Message: agent.Message{Role: agent.RoleAssistant, ToolCalls: calls}})
}
func done(text string) fake.ScriptedResult {
	return fake.Reply(agent.CompletionResponse{FinishReason: agent.FinishReasonStop,
		Message: agent.Message{Role: agent.RoleAssistant, Content: text}})
}

func TestRuntimeParity(t *testing.T) {
	r, req := fixture(t)
	replies := []fake.ScriptedResult{ask(call("c1", "http_overview")), ask(call("c2", "scrape_status")), done("查询完成 [E001] [E002]")}
	manualModel, adkModel := fake.New(replies...), fake.New(replies...)
	manual := investigation.Runner{Model: manualModel, ModelName: "offline", Reader: r}
	want, err := manual.Run(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	r.reads = 0
	adk := Runner{Model: adkModel, ModelName: "offline", Reader: r}
	got, err := adk.Run(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if r.reads != 2 || !reflect.DeepEqual(got, want) {
		t.Fatalf("ADK=%+v manual=%+v reads=%d", got, want, r.reads)
	}
	if !reflect.DeepEqual(adkModel.Requests(), manualModel.Requests()) {
		t.Fatalf("模型收到的历史或工具声明不一致\nADK=%+v\nmanual=%+v", adkModel.Requests(), manualModel.Requests())
	}
}

func TestTwoCallsExecuteNeither(t *testing.T) {
	r, req := fixture(t)
	m := fake.New(ask(call("c1", "http_overview"), call("c2", "scrape_status")), done("不应执行"))
	adk := Runner{Model: m, ModelName: "offline", Reader: r}
	got, err := adk.Run(t.Context(), req)
	if err == nil || got.StopReason != "invalid_response" || r.reads != 0 || m.Remaining() != 1 {
		t.Fatal(got, err, r.reads)
	}
}

func TestDuplicateKeyBeforeDecode(t *testing.T) {
	r, req := fixture(t)
	c := call("c1", "http_overview")
	c.Arguments = json.RawMessage(`{"app":"shop","\u0061pp":"other"}`)
	m := fake.New(ask(c), done("不应执行"))
	adk := Runner{Model: m, ModelName: "offline", Reader: r}
	got, err := adk.Run(t.Context(), req)
	if err == nil || got.StopReason != "invalid_response" || r.reads != 0 || m.Remaining() != 1 {
		t.Fatal(got, err, r.reads)
	}
}

func TestLastTurnRefusesTool(t *testing.T) {
	r, req := fixture(t)
	req.Limits.MaxTurns = 2
	m := fake.New(ask(call("c1", "http_overview")), ask(call("c2", "scrape_status")), done("不应执行"))
	adk := Runner{Model: m, ModelName: "offline", Reader: r}
	got, err := adk.Run(t.Context(), req)
	if err == nil || got.StopReason != "limit" || r.reads != 1 || len(got.Evidence) != 1 || m.Remaining() != 1 || len(m.Requests()[1].Tools) != 0 {
		t.Fatal(got, err, r.reads)
	}
}

func TestGateAcrossADKEvents(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		reply        fake.ScriptedResult
		hits         int
	}{
		{"duplicate_id", "repeated_id", ask(call("c1", "http_overview")), 0},
		{"unknown_tool", "tool_error", ask(call("c2", "run_shell")), 0},
		{"cached", "stop", ask(call("c2", "http_overview")), 1},
		{"out_of_scope", "stop", ask(agent.ToolCall{ID: "c2", Name: "http_overview", Arguments: json.RawMessage(`{"app":"other"}`)}), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, req := fixture(t)
			m := fake.New(ask(call("c1", "http_overview")), tc.reply, done("完成"))
			adk := Runner{Model: m, ModelName: "offline", Reader: r}
			got, err := adk.Run(t.Context(), req)
			if got.StopReason != tc.reason || (err == nil) != (tc.reason == "stop") || r.reads != 1 || got.Usage.CacheHits != tc.hits || len(got.Evidence) != 1 {
				t.Fatalf("reason=%s, reads=%d, hits=%d, err=%v", got.StopReason, r.reads, got.Usage.CacheHits, err)
			}
			if tc.name == "out_of_scope" && !m.Requests()[2].Messages[4].ToolResult.IsError {
				t.Fatal("missing tool rejection")
			}
		})
	}
}

func TestADKCancelledBeforeStart(t *testing.T) {
	r, req := fixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	m := fake.New(ask(call("c1", "http_overview")))
	adk := Runner{Model: m, ModelName: "offline", Reader: r}
	got, err := adk.Run(ctx, req)
	if !errors.Is(err, context.Canceled) || got.StopReason != "cancelled" || got.Usage.ModelCalls != 0 || r.reads != 0 {
		t.Fatal(got, err)
	}
}
