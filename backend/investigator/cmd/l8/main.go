// 第 5/8 课。只导出本地脱敏 Trace，不注册全局 Provider。
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"

	"github.com/kael777/agentforge/backend/investigator/internal/telemetry"
)

const usage = `go run ./cmd/l8 [--case counter|pool|429|backup|gap|quiet|idle|logs-down|unknown|cycle|tool-timeout|retry] [--review ok|drift] [--json] [--save FILE]
go run ./cmd/l8 replay FILE`

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	cancel()
	os.Exit(code)
}

func run(ctx context.Context, args []string, in io.Reader, out, terminal io.Writer) int {
	if slices.Equal(args, []string{"--help"}) {
		fmt.Fprintln(out, usage)
		return 0
	}
	if ctx.Err() != nil {
		return 130
	}
	if len(args) == 2 && args[0] == "replay" {
		v, err := load(args[1])
		if err != nil {
			fmt.Fprintln(terminal, "无法读取或校验追踪文件。")
			return 1
		}
		if render(out, v) != nil {
			return 1
		}
		return 0
	}
	flags := flag.NewFlagSet("l8", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	scene := flags.String("case", "counter", "离线样本")
	review := flags.String("review", "", "显式附加一次本地审批练习")
	asJSON := flags.Bool("json", false, "输出脱敏 Trace")
	save := flags.String("save", "", "仅新建文件")
	if flags.Parse(args) != nil || flags.NArg() != 0 ||
		!slices.Contains([]string{"counter", "pool", "429", "backup", "gap", "quiet", "idle", "logs-down", "unknown", "cycle", "tool-timeout", "retry"}, *scene) ||
		(*review != "" && ((*review != "ok" && *review != "drift") || (*scene != "counter" && *scene != "pool"))) {
		fmt.Fprintln(terminal, usage)
		return 2
	}
	ctx, run := telemetry.Begin(ctx)
	outcome := lesson(ctx, *scene, *review, in, terminal)
	view := run.Finish(outcome)
	if *save != "" {
		if err := saveNew(*save, view); err != nil {
			fmt.Fprintln(terminal, "无法保存追踪，请使用新的文件名。")
			return 1
		}
	}
	if *asJSON {
		if json.NewEncoder(out).Encode(view) != nil {
			return 1
		}
	} else if render(out, view) != nil {
		return 1
	}
	if ctx.Err() != nil || outcome == "cancelled" {
		return 130
	}
	if outcome != "stop" {
		return 3
	}
	return 0
}

func load(path string) (telemetry.View, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > telemetry.MaxSnapshotBytes {
		return telemetry.View{}, os.ErrInvalid
	}
	f, err := os.Open(path)
	if err != nil {
		return telemetry.View{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, telemetry.MaxSnapshotBytes+1))
	if err != nil {
		return telemetry.View{}, err
	}
	return telemetry.Replay(data)
}

func saveNew(path string, v telemetry.View) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if _, err := telemetry.Replay(data); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_EXCL|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}
