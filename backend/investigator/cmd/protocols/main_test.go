package main

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

// demo 用当前可执行文件开启 stdio 子进程。测试二进制也走同一条命令行入口。
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestDemoRealStdioAndLoopback(t *testing.T) {
	for _, tc := range []struct{ args, verdict, last string }{
		{"demo --case counter demo/shop", "weakened", "db_pool"},
		{"demo --case 429 demo/shop", "observed_429", "error_signals"},
		{"demo --case backup --goal backup demo/shop", "stale", "backup_freshness"},
		{"demo --case backup --goal backup demo/blog", "fresh", "backup_freshness"},
	} {
		t.Run(tc.verdict, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			var out bytes.Buffer
			if err := run(ctx, strings.Fields(tc.args), &out); err != nil {
				t.Fatal(err, out.String())
			}
			for _, word := range []string{"tools/list", "Agent Card", "SendMessage", "GetTask", "TASK_STATE_COMPLETED", "E001", tc.last, tc.verdict} {
				if !strings.Contains(out.String(), word) {
					t.Fatalf("missing %s in %s", word, out.String())
				}
			}
			if strings.Contains(out.String(), "INJECT") {
				t.Fatal("raw log")
			}
		})
	}
}

func TestCLIRejectsOtherTargetsAndAddresses(t *testing.T) {
	for _, arg := range []string{"mcp prod/shop", "serve demo/other", "demo --goal restart demo/shop", "demo --case shell demo/blog", "get bad id", "submit 0 login", "submit 65536 backup", "get http://example.org task", "submit 45812 restart", "serve --host 0.0.0.0 demo/shop", "mcp demo/shop extra"} {
		var out bytes.Buffer
		if err := run(t.Context(), strings.Fields(arg), &out); err == nil || out.Len() != 0 {
			t.Errorf("%q %s", arg, out.String())
		}
	}
}

func TestSeparateSubmitAndGet(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	reader, writer := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := run(ctx, []string{"serve", "--case", "backup", "demo/shop"}, writer)
		writer.CloseWithError(err)
		done <- err
	}()
	defer func() { cancel(); reader.Close(); <-done }()
	scan := bufio.NewScanner(reader)
	var port string
	for scan.Scan() {
		if strings.HasPrefix(scan.Text(), "PORT=") {
			port = strings.TrimPrefix(strings.Fields(scan.Text())[0], "PORT=")
			break
		}
	}
	if port == "" {
		t.Fatal(scan.Err())
	}
	var out bytes.Buffer
	if err := run(ctx, []string{"submit", port, "backup"}, &out); err != nil {
		t.Fatal(err)
	}
	id := strings.Fields(out.String())[2]
	for {
		out.Reset()
		if err := run(ctx, []string{"get", port, id}, &out); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), "TASK_STATE_COMPLETED") {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(15 * time.Millisecond):
		}
	}
	if !strings.Contains(out.String(), "stale") || !strings.Contains(out.String(), id) {
		t.Fatal(out.String())
	}
}
