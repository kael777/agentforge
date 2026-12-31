package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestIndexCLIFlags(t *testing.T) {
	for _, args := range [][]string{{"--chat", "kael", "--pg"}, {"--chat", "kael", "--minilm", "python"}, {"--chat", "kael", "--db", "", "--pg"}} {
		if err := runCLI(t.Context(), args, strings.NewReader(""), io.Discard); err == nil {
			t.Fatal("missing SQLite file", args)
		}
	}
}

func TestIndexWorkerRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var calls []time.Time
		var out bytes.Buffer
		watchIndex(ctx, &out, func(ctx context.Context, limit int) (int, error) {
			calls = append(calls, time.Now())
			switch len(calls) {
			case 1, 2:
				return 0, errors.New("offline")
			case 3:
				return 1, nil
			default:
				cancel()
				return 0, nil
			}
		})
		if len(calls) != 4 || calls[1].Sub(calls[0]) != 2*time.Second || calls[2].Sub(calls[1]) != 4*time.Second || calls[3].Sub(calls[2]) != 2*time.Second || !strings.Contains(out.String(), "本次确认 1") {
			t.Fatal(calls, out.String())
		}
	})
}

func TestProjectionChat(t *testing.T) {
	if os.Getenv("AF_L47_TEST") != "1" {
		t.Skip("start pgvector")
	}
	t.Chdir("../..")
	interpreters := []string{""}
	if python := os.Getenv("AF_L48_PYTHON"); python != "" {
		interpreters = append(interpreters, python)
	}
	for _, python := range interpreters {
		args := []string{"--chat", "kael", "--db", filepath.Join(t.TempDir(), "local.sqlite"), "--pg"}
		if python != "" {
			args = append(args, "--minilm", python)
		}
		run := func(script string, wants ...string) {
			t.Helper()
			var out bytes.Buffer
			if err := runCLI(t.Context(), args, strings.NewReader(script), &out); err != nil {
				t.Fatal(err)
			}
			for _, want := range wants {
				if !strings.Contains(out.String(), want) {
					t.Fatalf("missing %q in %s", want, out.String())
				}
			}
		}
		run("/new incident demo/shop\n查 5xx\n/remember\n/index\n/new review demo/shop\n/recall 5xx\n", "待同步 1", "向量来源 SQLite", "来源 incident")
		run("/use review\n/sync\n/recall 5xx\n/rebuild\n/index\n/sync\n", "本次确认 1", "向量来源 pgvector", "待同步 1", "待同步 0")
		run("/use incident\n/forget\n/use review\n/recall 5xx\n/sync\n", "未找到相关历史观测", "本次确认 1", "待同步 0")
	}
}

type stopAfterAck struct {
	bytes.Buffer
	stop context.CancelFunc
}

func (w *stopAfterAck) Write(p []byte) (int, error) {
	n, err := w.Buffer.Write(p)
	if strings.Contains(w.String(), "本次确认 1") {
		w.stop()
	}
	return n, err
}

func TestWorkerResumesSQLite(t *testing.T) {
	if os.Getenv("AF_L47_TEST") != "1" {
		t.Skip("start pgvector")
	}
	t.Chdir("../..")
	path := filepath.Join(t.TempDir(), "worker.sqlite")
	args := []string{"--chat", "kael", "--db", path}
	var out bytes.Buffer
	if err := runCLI(t.Context(), args, strings.NewReader("/new incident demo/shop\n查 5xx\n/remember\n"), &out); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	w := &stopAfterAck{stop: stop}
	if err := runCLI(ctx, []string{"--watch-index", path}, strings.NewReader(""), w); err != nil || !strings.Contains(w.String(), "本次确认 1") {
		t.Fatal(err, w.String())
	}
	script := "/new review demo/shop\n/recall 5xx\n/use incident\n/forget\n/sync\n"
	if err := runCLI(t.Context(), append(args, "--pg"), strings.NewReader(script), &out); err != nil || !strings.Contains(out.String(), "向量来源 pgvector") {
		t.Fatal(err, out.String())
	}
}
