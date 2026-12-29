// L1 每次运行只发一轮 Chat Completions 请求，默认发往本机测试服务。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/chat"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:], os.Stdout)
	stop()
	if err != nil {
		if errors.Is(err, chat.ErrMissingKey) {
			fmt.Fprintln(os.Stderr, "未配置 DEEPSEEK_API_KEY，未发送请求。去掉 --live 即可离线练习。")
		} else {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	const usage = "go run ./cmd/l1 [--tools] [--live]  默认本机模拟，--tools 声明工具，--live 向 DeepSeek 发一次可能计费的请求"
	fs := flag.NewFlagSet("l1", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	live := fs.Bool("live", false, "")
	tools := fs.Bool("tools", false, "")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(out, usage)
		return nil
	} else if err != nil || fs.NArg() != 0 {
		return errors.New(usage)
	}

	result, err := singleTurn(ctx, *live, request(*tools), out)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "\n[2] finish_reason=%s\n", result.FinishReason)
	if result.Message.Content != "" {
		fmt.Fprintf(out, "assistant=%q\n", result.Message.Content)
	}
	for _, call := range result.Message.ToolCalls {
		fmt.Fprintf(out, "tool=%q id=%q，未执行工具\n", call.Name, call.ID)
	}
	if result.UsageKnown {
		u := result.Usage
		fmt.Fprintf(out, "usage=%d input=%d output=%d\n", u.TotalTokens, u.InputTokens, u.OutputTokens)
	} else {
		fmt.Fprintln(out, "usage=unknown")
	}
	return nil
}

func singleTurn(ctx context.Context, live bool, req agent.CompletionRequest, out io.Writer) (agent.CompletionResponse, error) {
	var model agent.LLMProvider
	var err error
	if live {
		model, err = chat.New(chat.DeepSeek)
		if err == nil {
			fmt.Fprintln(out, "[1] DeepSeek 云端 · 仅发送一次合成问题")
		}
	} else {
		server := demoServer(out)
		defer server.Close() // 等服务端打印完请求体，再由 run 打印结果。
		model, err = chat.NewLocal(chat.DeepSeek, server.URL)
	}
	if err != nil {
		return agent.CompletionResponse{}, err
	}
	// 对照 L0 的 YourTurn。这里仍然只有一次 Complete。
	return model.Complete(ctx, req)
}
