package l0_test

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"reflect"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
	"github.com/kael777/agentforge/backend/investigator/lessons/l0"
)

var practice = flag.Bool("practice", false, "检查 L0 独立练习")

func TestTurn(t *testing.T) {
	run, tool, name := l0.Reference, "scrape_status", "Reference"
	if *practice {
		run, tool, name = l0.YourTurn, "http_overview", "YourTurn"
	}
	t.Run(name, func(t *testing.T) {
		const question = "过去十五分钟的 API 有异常吗？"
		want := agent.CompletionResponse{
			Message: agent.Message{
				Role: agent.RoleAssistant,
				ToolCalls: []agent.ToolCall{{
					ID: "call-42", Name: tool, Arguments: json.RawMessage(`{}`),
				}},
			},
			FinishReason: agent.FinishReasonToolCalls,
		}
		// 第二条回复让多余的调用也会被记录，避免脚本耗尽掩盖问题。
		p := fake.New(fake.Reply(want), fake.Fail(errors.New("本课只允许一轮")))
		got, err := run(t.Context(), p, question)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("要保留模型原始响应，收到 %+v", got)
		}
		requests := p.Requests()
		if len(requests) != 1 {
			t.Fatalf("期望一次模型请求，实际 %d 次", len(requests))
		}
		req := requests[0]
		if req.Model != "fake" || !reflect.DeepEqual(req.Messages, []agent.Message{{Role: agent.RoleUser, Content: question}}) {
			t.Fatalf("模型应为 fake，历史只包含传入的用户问题，收到 %+v", req)
		}
		if len(req.Tools) != 1 || req.Tools[0].Name != tool || req.Tools[0].Description == "" {
			t.Fatalf("请声明一个带说明的 %s 工具，收到 %+v", tool, req.Tools)
		}
		var schema map[string]any
		if err := json.Unmarshal(req.Tools[0].InputSchema, &schema); err != nil {
			t.Fatalf("工具的 input_schema 无法解析：%v", err)
		}
		props, ok := schema["properties"].(map[string]any)
		if schema["type"] != "object" || !ok || len(props) != 0 || schema["additionalProperties"] != false {
			t.Fatalf("工具参数只能是空对象，收到 %s", req.Tools[0].InputSchema)
		}
	})
	t.Run(name+"/provider_error", func(t *testing.T) {
		failure := errors.New("模拟模型离线")
		_, err := run(t.Context(), fake.New(fake.Fail(failure)), "test")
		if !errors.Is(err, failure) {
			t.Fatalf("应透传模型错误，收到 %v", err)
		}
	})
	t.Run(name+"/cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := run(ctx, fake.New(), "test")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("应传递调用方的 ctx，收到 %v", err)
		}
	})
}
