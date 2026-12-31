package evals

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
)

func message(content string) agent.CompletionResponse {
	return agent.CompletionResponse{Message: agent.Message{Role: agent.RoleAssistant, Content: content}, FinishReason: agent.FinishReasonStop}
}

func TestJudgeUsesBlindProjection(t *testing.T) {
	_, c, a := example(t, "counter")
	reply := message(`{"clarity":0,"actionability":2}`)
	reply.UsageKnown = true
	reply.Usage = agent.TokenUsage{TotalTokens: 15}
	p := fake.New(fake.Reply(reply))
	j := Judge{Provider: p, Model: "local"}
	result := j.Review(t.Context(), c.Input.Goal, a.Report)
	if result.Status != "scored" || *result.Clarity != 0 || *result.Actionability != 2 || *result.Tokens != 15 {
		t.Fatal(result)
	}
	req := p.Requests()[0]
	if len(req.Tools) != 0 || len(req.Messages) != 2 || req.Messages[0].Role != agent.RoleSystem || req.Messages[1].Role != agent.RoleUser || req.Model != "local" {
		t.Fatal(req)
	}
	raw := req.Messages[1].Content
	for _, secret := range []string{"demo/shop", a.Run.RunID, "E005", "lab-fast", "weakened", "required", "counter\"", "db_timeout", "api-01", "trace_id"} {
		if strings.Contains(raw, secret) {
			t.Fatal("unexpected metadata", raw)
		}
	}
	if !strings.Contains(raw, "数据库超时") || !strings.Contains(raw, "请求链路") {
		t.Fatal(raw)
	}
}

func TestJudgeAbstainsOnInvalidOutput(t *testing.T) {
	_, c, a := example(t, "pool")
	bad := []string{`{"clarity":2}`, `{"clarity":null,"actionability":1}`, `{"clarity":-1,"actionability":2}`,
		`{"clarity":2,"actionability":3}`, `{"clarity":2.5,"actionability":0}`,
		`{"clarity":2,"actionability":2,"passed":true}`, `{"clarity":1,"clarity":2,"actionability":2}`,
		`{"Clarity":1,"actionability":2}`, `{"clarity":2,"actionability":2}{}`, strings.Repeat("x", 3000)}
	for _, raw := range bad {
		j := Judge{Provider: fake.New(fake.Reply(message(raw))), Model: "test"}
		if v := j.Review(t.Context(), c.Input.Goal, a.Report); v.Status != "invalid" || v.Clarity != nil || v.Actionability != nil {
			t.Fatal(raw, v)
		}
	}
	msg := message(`{"clarity":1,"actionability":2}`)
	msg.Message.ToolCalls = []agent.ToolCall{{Name: "restart"}}
	for _, result := range []fake.ScriptedResult{fake.Reply(msg), fake.Fail(errors.New("PRIVATE"))} {
		judge := Judge{Provider: fake.New(result), Model: "test"}
		v := judge.Review(t.Context(), c.Input.Goal, a.Report)
		data, _ := json.Marshal(v)
		if v.Status == "scored" || v.Clarity != nil || strings.Contains(string(data), "PRIVATE") {
			t.Fatal(v)
		}
	}
}

type slowJudge struct{}

func (slowJudge) Complete(ctx context.Context, req agent.CompletionRequest) (agent.CompletionResponse, error) {
	<-ctx.Done()
	return message(`{"clarity":1,"actionability":1}`), ctx.Err()
}

func TestJudgeTimeout(t *testing.T) {
	_, c, a := example(t, "counter")
	judge := Judge{Provider: slowJudge{}, Model: "test", Timeout: 10 * time.Millisecond}
	if v := judge.Review(t.Context(), c.Input.Goal, a.Report); v.Status != "unavailable" || v.Clarity != nil {
		t.Fatal(v)
	}
}
