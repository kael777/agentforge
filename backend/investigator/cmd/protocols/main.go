// 本地协议课堂。只有 mcp 模式在 stdout 上输出协议帧。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kael777/agentforge/backend/investigator/internal/adkrun"
	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/protocols"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

const usage = `go run ./cmd/protocols demo [--case counter] [--goal login|backup] demo/shop|demo/blog
go run ./cmd/protocols mcp|serve [--case counter] demo/shop|demo/blog
go run ./cmd/protocols submit PORT login|backup
go run ./cmd/protocols get|cancel PORT TASK_ID`

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 || args[0] == "--help" {
		_, err := fmt.Fprintln(out, usage)
		return err
	}
	mode := args[0]
	switch mode {
	case "submit", "get", "cancel":
		return request(ctx, args, out)
	case "mcp", "serve", "demo":
	default:
		return errors.New(usage)
	}
	fs := flag.NewFlagSet(mode, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	scene := fs.String("case", "counter", "本地样本")
	goal := "login"
	if mode == "demo" {
		fs.StringVar(&goal, "goal", "login", "调查目标")
	}
	if fs.Parse(args[1:]) != nil || fs.NArg() != 1 || goal != "login" && goal != "backup" {
		return errors.New(usage)
	}
	target, err := ops.ParseTarget(fs.Arg(0))
	if err != nil {
		return err
	}
	src := source.DemoIncident(*scene)
	scope, err := src.Bind(ctx, target, 15*time.Minute)
	if err != nil {
		return err
	}
	if mode == "mcp" {
		server, err := protocols.NewToolServer(scope, src)
		if err != nil {
			return err
		}
		return server.Run(ctx, &mcp.StdioTransport{})
	}
	if mode == "demo" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	// 子进程路径由宿主确定，参数只来自已绑定的离线场景。
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	command := exec.CommandContext(ctx, exe, "mcp", "--case", *scene, scope.Target)
	startup, cancel := context.WithTimeout(ctx, 10*time.Second)
	tools, err := protocols.OpenTools(startup, &mcp.CommandTransport{Command: command, MaxLineLength: 128 << 10})
	cancel()
	if err != nil {
		return err
	}
	defer tools.Close()
	var names []string
	for _, tool := range tools.Definitions() {
		names = append(names, tool.Name)
	}
	fmt.Fprintf(out, "[MCP tools/list] %s · %s\n", scope.Target, strings.Join(names, ", "))

	workflow := inv.Workflow{Source: src, Probes: tools, Specialists: adkrun.Specialists{}, Routing: inv.LabRouting(false, false)}
	return serve(ctx, mode, inv.Goal(goal), out, func(ctx context.Context, goal inv.Goal) (inv.Report, error) {
		return workflow.Run(ctx, target, goal, inv.Limits{})
	})
}

func serve(ctx context.Context, mode string, goal inv.Goal, out io.Writer, run protocols.Investigate) error {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	base := "http://" + listener.Addr().String()
	handler, err := protocols.NewAgentHandler(base, run)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second}
	stopped := make(chan error, 1)
	go func() { stopped <- srv.Serve(listener) }()
	defer srv.Close()
	if mode == "demo" {
		return demo(ctx, base, goal, out)
	}
	fmt.Fprintf(out, "[A2A] %s/.well-known/agent-card.json\nPORT=%d · Ctrl+C 停止\n", base, listener.Addr().(*net.TCPAddr).Port)
	select {
	case err := <-stopped:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func demo(ctx context.Context, base string, goal inv.Goal, out io.Writer) error {
	card, client, err := protocols.Discover(ctx, base)
	if err != nil {
		return err
	}
	defer client.Destroy()
	var skills []string
	for _, skill := range card.Skills {
		skills = append(skills, skill.ID)
	}
	fmt.Fprintf(out, "[A2A Agent Card] %s · %s\n", card.Name, strings.Join(skills, ", "))
	task, err := protocols.Submit(ctx, client, goal)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "[A2A SendMessage] %s · %s · %s\n", goal, task.ID, task.Status.State)
	task, err = protocols.Wait(ctx, client, task.ID)
	if err != nil {
		return err
	}
	if !task.Status.State.Terminal() {
		return errors.New("任务未结束")
	}
	return render(out, "GetTask", task)
}

func request(ctx context.Context, args []string, out io.Writer) error {
	if len(args) != 3 {
		return errors.New(usage)
	}
	port, err := strconv.ParseUint(args[1], 10, 16)
	if err != nil || port == 0 {
		return errors.New(usage)
	}
	if args[0] == "submit" {
		if args[2] != "login" && args[2] != "backup" {
			return errors.New(usage)
		}
	} else if _, err := uuid.Parse(args[2]); err != nil {
		return errors.New(usage)
	}
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	_, client, err := protocols.Discover(ctx, base)
	if err != nil {
		return err
	}
	defer client.Destroy()
	var task *a2a.Task
	var method string
	switch args[0] {
	case "submit":
		method = "SendMessage"
		task, err = protocols.Submit(ctx, client, inv.Goal(args[2]))
	case "get":
		method = "GetTask"
		task, err = client.GetTask(ctx, &a2a.GetTaskRequest{ID: a2a.TaskID(args[2])})
	case "cancel":
		method = "CancelTask"
		task, err = client.CancelTask(ctx, &a2a.CancelTaskRequest{ID: a2a.TaskID(args[2])})
	}
	if err != nil {
		return err
	}
	return render(out, method, task)
}

func render(out io.Writer, method string, task *a2a.Task) error {
	fmt.Fprintf(out, "[A2A %s] %s · %s\n", method, task.ID, task.Status.State)
	if !task.Status.State.Terminal() || task.Status.State == a2a.TaskStateCanceled {
		return nil
	}
	report, err := protocols.ReadReport(task)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "[Artifact] %s · %s\n", report.Target, report.Goal)
	for _, f := range report.Facts {
		fmt.Fprintf(out, "  %s  %s  %s\n", f.ID, f.Tool, f.Summary)
	}
	fmt.Fprintf(out, "[结论] %s · %s\n[下一步] %s\n", report.Conclusion.Verdict, report.Conclusion.Reason, report.Conclusion.Next)
	return nil
}
