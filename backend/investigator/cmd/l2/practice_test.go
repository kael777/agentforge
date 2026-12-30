package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/chat"
	"github.com/kael777/agentforge/backend/investigator/internal/diagnostics"
	"github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
	"github.com/kael777/agentforge/backend/investigator/internal/tools"
)

var practice = flag.Bool("practice", false, "用你写的 http_overview 执行完整往返")

type yourHTTPOverview struct {
	scope  ops.Scope
	reader ops.HTTPReader
}

// 沿用参考版的工具声明，练习只需写执行逻辑。
func (t yourHTTPOverview) Definition() agent.ToolDefinition {
	return diagnostics.HTTPOverview(t.scope, t.reader).Definition()
}

func (t yourHTTPOverview) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	// 1. 用 tools.DecodeArguments(args, &struct{}{}) 确保模型只传了空对象。失败立即返回。
	if err := tools.DecodeArguments(args, &struct{}{}); err != nil {
		return "", err
	}
	// 2. 调用 t.reader.Overview(ctx, t.scope) 读取授权范围内的统计，检查错误。
	ops, err := t.reader.Overview(ctx, t.scope)
	if err != nil {
		return "", err
	}
	// 3. 用 json.Marshal 序列化统计结果，返回字符串和错误。不要在这里填 c1 或 E001。
	data, err := json.Marshal(ops)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

type trackedReader struct {
	source.Metrics
	reads int
}

func (r *trackedReader) Overview(ctx context.Context, scope ops.Scope) (ops.Overview, error) {
	r.reads++
	return r.Metrics.Overview(ctx, scope)
}

func TestHTTPPractice(t *testing.T) {
	if !*practice {
		t.Skip("加 -practice 验收 L2 练习")
	}
	for _, tc := range []struct{ app, want string }{{"shop", "API 共 200 次请求，5 次 5xx"}, {"blog", "API 共 37 次请求，0 次 5xx"}} {
		t.Run(tc.app, func(t *testing.T) {
			ctx := t.Context()
			reader := &trackedReader{Metrics: source.Metrics{Sites: source.Fixture{}}}
			scope, err := reader.Bind(ctx, ops.Target{Environment: "demo", App: tc.app}, 15*time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			registry, err := tools.NewRegistry(yourHTTPOverview{scope, reader})
			if err != nil {
				t.Fatal(err)
			}

			_, err = registry.Execute(ctx, agent.ToolCall{ID: "c0", Name: "http_overview", Arguments: json.RawMessage(`{"app":"other"}`)})
			var rejected *tools.ExecutionError
			if !errors.As(err, &rejected) || rejected.Code != tools.ErrorCodeInvalidArgs || reader.reads != 0 {
				t.Fatal("第一步，必须在读取前拒绝额外参数 app")
			}
			var log bytes.Buffer
			server := httptest.NewServer(simulator("http_overview", &log))
			model, err := chat.NewLocal(chat.DeepSeek, server.URL)
			if err != nil {
				server.Close()
				t.Fatal(err)
			}
			req := agent.CompletionRequest{Model: "deepseek-flash", MaxOutputTokens: 128, Messages: []agent.Message{{Role: agent.RoleUser, Content: scope.Target + " 最近 15 分钟 API 有多少次请求和 5xx？"}}}
			result, err := investigation.RoundTrip(ctx, model, registry, req)
			server.Close()
			if reader.reads != 1 {
				t.Fatalf("第二步，应该只读一次，实际 %d 次", reader.reads)
			}
			if err != nil || !strings.Contains(result.Message.Content, tc.want) {
				t.Fatalf("第三步，核对序列化结果和目标。%v %s", err, result.Message.Content)
			}
			t.Log(log.String(), result.Message.Content)
		})
	}
}
