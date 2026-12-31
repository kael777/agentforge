// 第 4/8 课。审批只会产生内存中的模拟事件，不连接任何真实执行器。
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"

	"github.com/kael777/agentforge/backend/investigator/internal/approval/exercise"
)

const usage = "go run ./cmd/l7 [--case ok|drift|expired|stale|gateway|changed|access-lost|revoked|injection]"

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdin, os.Stdout)
	cancel()
	os.Exit(code)
}

func run(ctx context.Context, args []string, in io.Reader, out io.Writer) int {
	if slices.Equal(args, []string{"--help"}) {
		fmt.Fprintln(out, usage)
		return 0
	}
	fs := flag.NewFlagSet("l7", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	scene := fs.String("case", "drift", "离线场景")
	if fs.Parse(args) != nil || fs.NArg() != 0 || !slices.Contains([]string{"ok", "drift", "expired", "stale", "gateway", "changed", "access-lost", "revoked", "injection"}, *scene) {
		fmt.Fprintln(out, usage)
		return 2
	}
	if ctx.Err() != nil {
		return 130
	}
	outcome := exercise.Run(ctx, *scene, in, out)
	if ctx.Err() != nil {
		return 130
	}
	if outcome != "dry_run_only" {
		return 3
	}
	return 0
}
