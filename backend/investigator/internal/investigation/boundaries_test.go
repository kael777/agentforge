package investigation

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

func withArgs(id, body string) agent.CompletionResponse {
	resp := ask(id, "http_overview")
	resp.Message.ToolCalls[0].Arguments = json.RawMessage(body)
	return resp
}

func TestRejectBeforeRead(t *testing.T) {
	pair := ask("c1", "http_overview")
	pair.Message.ToolCalls = append(pair.Message.ToolCalls, ask("c2", "scrape_status").Message.ToolCalls[0])
	stopCall := ask("c1", "http_overview")
	stopCall.FinishReason = agent.FinishReasonStop
	for _, tc := range []struct {
		name   string
		reply  agent.CompletionResponse
		reason string
	}{
		{"multiple", pair, "invalid_response"},
		{"duplicate_key", withArgs("c1", `{"x":1,"\u0078":2}`), "invalid_response"},
		{"null", withArgs("c1", "null"), "invalid_response"},
		{"oversized", withArgs("c1", strings.Repeat(" ", 2047)+"{}"), "limit"},
		{"unknown", ask("c1", "run_shell"), "tool_error"},
		{"empty_id", ask("   ", "http_overview"), "invalid_response"},
		{"empty_answer", answer(" "), "invalid_response"},
		{"stop_with_call", stopCall, "invalid_response"},
		{"truncated", agent.CompletionResponse{FinishReason: agent.FinishReasonLength, Message: pair.Message}, "length"},
		{"empty_calls", agent.CompletionResponse{FinishReason: agent.FinishReasonToolCalls, Message: answer("").Message}, "invalid_response"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, m, reader := scripted(tc.reply, answer("不应执行"))
			got, err := r.Run(t.Context(), example(t))
			if err == nil || got.StopReason != tc.reason || m.Remaining() != 1 || reader.reads+reader.scrapes != 0 || len(got.Evidence) != 0 {
				t.Fatal(got, err)
			}
		})
	}
}

func TestOneCorrection(t *testing.T) {
	bad := withArgs("c2", `{"app":"other"}`)
	r, m, reader := scripted(ask("c1", "http_overview"), bad, withArgs("c3", `{"app":"other"}`), answer("不应执行"))
	got, err := r.Run(t.Context(), example(t))
	if err == nil || reader.reads != 1 || len(got.Evidence) != 1 || m.Remaining() != 1 {
		t.Fatal(got, err)
	}
	feedback := m.Requests()[2].Messages[4].ToolResult
	if !feedback.IsError || feedback.ToolCallID != "c2" || !strings.Contains(feedback.Content, "invalid_arguments") || strings.Contains(feedback.Content, "other") {
		t.Fatal(feedback)
	}

	r, _, reader = scripted(bad, ask("c3", "http_overview"), answer("已修正"))
	got, err = r.Run(t.Context(), example(t))
	if err != nil || reader.reads != 1 || got.Usage.ToolCalls != 2 || len(got.Evidence) != 1 || got.Evidence[0].ID != "E001" {
		t.Fatal(got, err)
	}
}

func TestRunLimitsAndUsage(t *testing.T) {
	req := example(t)
	req.Limits.MaxTurns = 2
	call, final := ask("c1", "http_overview"), answer("已完成")
	for _, resp := range []*agent.CompletionResponse{&call, &final} {
		resp.UsageKnown = true
		resp.Usage = agent.TokenUsage{InputTokens: 3, OutputTokens: 2, TotalTokens: 5}
	}
	r, m, _ := scripted(call, final)
	got, err := r.Run(t.Context(), req)
	if err != nil || !got.Usage.TokensKnown || got.Usage.Tokens.TotalTokens != 10 || len(m.Requests()[1].Tools) != 0 {
		t.Fatal(got, err)
	}
	r, _, _ = scripted(call, answer("未上报用量"))
	got, err = r.Run(t.Context(), req)
	if err != nil || got.Usage.TokensKnown || got.Usage.Tokens.TotalTokens != 5 {
		t.Fatal(got, err)
	}
	req.Limits.MaxTurns = 1
	r, m, _ = scripted(final, call)
	got, err = r.Run(t.Context(), req)
	if err != nil || len(m.Requests()[0].Tools) != 0 || m.Remaining() != 1 || got.Usage.ToolCalls != 0 {
		t.Fatal(got, err)
	}
	req.Question = strings.Repeat("试", 2001)
	if got, err = r.Run(t.Context(), req); err == nil || got.Usage.ModelCalls != 0 || m.Remaining() != 1 {
		t.Fatal(got, err)
	}
	req = example(t)
	req.Limits.MaxTurns = -1
	if _, err = r.Run(t.Context(), req); err == nil || m.Remaining() != 1 {
		t.Fatal("negative limit")
	}
}

func TestFailedAttemptsCount(t *testing.T) {
	cause := errors.New("model failed")
	r, _, reader := scripted()
	r.Model = fake.New(fake.Fail(cause))
	got, err := r.Run(t.Context(), example(t))
	if !errors.Is(err, cause) || got.StopReason != "model_error" || got.Usage.ModelCalls != 1 || got.Usage.TokensKnown {
		t.Fatal(got, err)
	}
	reader.failure = errors.New("read failed")
	r.Model = fake.New(fake.Reply(ask("c1", "http_overview")))
	got, err = r.Run(t.Context(), example(t))
	if !errors.Is(err, reader.failure) || got.StopReason != "tool_error" || got.Usage.ToolCalls != 1 || len(got.Evidence) != 0 {
		t.Fatal(got, err)
	}
}

type slowReader struct{ measurements }

func (s *slowReader) Overview(ctx context.Context, scope ops.Scope) (ops.Overview, error) {
	<-ctx.Done()
	return ops.Overview{Scope: scope}, nil
}

func TestToolDeadline(t *testing.T) {
	req := example(t)
	req.Limits.ToolTimeout = 10 * time.Millisecond
	r, m, _ := scripted(ask("c1", "http_overview"), answer("不应执行"))
	r.Reader = &slowReader{}
	got, err := r.Run(t.Context(), req)
	if !errors.Is(err, context.DeadlineExceeded) || got.StopReason != "deadline" || got.Usage.ToolCalls != 1 || len(got.Evidence) != 0 || m.Remaining() != 1 {
		t.Fatal(got, err)
	}
}

func TestLedgerRejectsUnusableData(t *testing.T) {
	scope := example(t).Scope
	book := ledger{scope: scope}
	data, _ := json.Marshal(ops.Overview{Scope: scope})
	for _, content := range []string{"null", string(data[:len(data)-1]), strings.Replace(string(data), "shop", "blog", 1), strings.Repeat(" ", maxResult+1)} {
		if _, err := book.add("http_overview", content); err == nil || len(book.items) > 0 {
			t.Fatal("bad evidence accepted")
		}
	}
	book.size = maxEvidence - 1
	if _, err := book.add("http_overview", string(data)); !errors.Is(err, errLimit) || len(book.items) > 0 {
		t.Fatal(err)
	}
}
