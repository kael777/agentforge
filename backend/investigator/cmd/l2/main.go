// L2 使用真正的 SDK 与本机模拟模型完成一次只读工具往返。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/chat"
	"github.com/kael777/agentforge/backend/investigator/internal/diagnostics"
	"github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
	"github.com/kael777/agentforge/backend/investigator/internal/tools"
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("l2", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	name := fs.String("tool", "http_overview", "模拟模型选择哪个工具")
	if fs.Parse(args) != nil || fs.NArg() != 1 || (*name != "scrape_status" && *name != "http_overview") {
		return errors.New("go run ./cmd/l2 [--tool scrape_status|http_overview] demo/shop|demo/blog")
	}
	target, err := ops.ParseTarget(fs.Arg(0))
	if err != nil {
		return err
	}
	reader := source.Metrics{Sites: source.Fixture{}}
	scope, err := reader.Bind(ctx, target, 15*time.Minute)
	if err != nil {
		return err
	}
	registry, err := tools.NewRegistry(diagnostics.ScrapeStatus(scope, reader), diagnostics.HTTPOverview(scope, reader))
	if err != nil {
		return err
	}

	question := "API 有多少次请求和 5xx？"
	if *name == "scrape_status" {
		question = "API 实例和网关的采样覆盖完整吗？"
	}
	prompt := fmt.Sprintf("%s 的 %s 服务，最近 15 分钟，%s", scope.Target, scope.Service, question)
	req := agent.CompletionRequest{Model: "deepseek-flash", MaxOutputTokens: 128,
		Messages: []agent.Message{{Role: agent.RoleUser, Content: prompt}}}

	// --tool 只控制本机脚本的第一条回复，真正的派发在 RoundTrip 内。
	fmt.Fprintln(out, "L2 · 本机模拟模型 + Go 只读工具 + 合成观测")
	server := httptest.NewServer(simulator(*name, out))
	model, err := chat.NewLocal(chat.DeepSeek, server.URL)
	if err != nil {
		server.Close()
		return err
	}
	answer, err := investigation.RoundTrip(ctx, model, registry, req)
	server.Close()
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "[最终回答]", answer.Message.Content)
	return nil
}
