// L3 用真实 SDK 访问本机模拟模型，不提供云端开关。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"os/signal"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/chat"
	"github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("l3", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	window := fs.Duration("window", 15*time.Minute, "离线样本窗口")
	if fs.Parse(args) != nil || fs.NArg() != 1 {
		return errors.New("go run ./cmd/l3 [--window 5m|15m|1h] demo/shop|demo/blog")
	}
	target, err := ops.ParseTarget(fs.Arg(0))
	if err != nil {
		return err
	}
	reader := source.Metrics{Sites: source.Fixture{}}
	scope, err := reader.Bind(ctx, target, *window)
	if err != nil {
		return err
	}

	const question = "API 有多少请求和 5xx？如果有 5xx，再查实例和网关的采样覆盖。"
	fmt.Fprintf(out, "L3 · 本机模拟模型 · %s · %d 分钟的合成观测\n%s\n", scope.Target, int(window.Minutes()), question)
	server := httptest.NewServer(simulator(out))
	model, err := chat.NewLocal(chat.DeepSeek, server.URL)
	if err != nil {
		server.Close()
		return err
	}
	runner := investigation.Runner{Model: model, ModelName: "deepseek-flash", Reader: reader}
	result, err := runner.Run(ctx, investigation.Request{Question: question, Scope: scope})
	server.Close()
	fmt.Fprintf(out, "[结束] %s · 模型 %d 轮 · 工具申请 %d 次 · 证据 %d 份\n", result.StopReason, result.Usage.ModelCalls, result.Usage.ToolCalls, len(result.Evidence))
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "[回答草稿]", result.Proposal)
	return nil
}
