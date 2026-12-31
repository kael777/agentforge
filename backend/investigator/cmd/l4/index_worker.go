package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/adkrun"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
	"github.com/kael777/agentforge/backend/investigator/internal/vectorstore"
)

// 独立进程只投递本地已有的向量，不载入模型，不发起新会话。
func runIndexWorker(ctx context.Context, path string, out io.Writer) error {
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return errors.New("请先用 --chat 和 --db 创建 SQLite 会话文件")
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	db, err := vectorstore.LabPool(ctx, "lessons/pgvector/lab.password")
	if err != nil {
		return err
	}
	defer db.Close()
	s, err := adkrun.OpenSQLiteTasks(ctx, path, offline{}, "offline", source.Metrics{Sites: source.Fixture{}}, demoAllow, adkrun.WithProjection(db))
	if err != nil {
		return err
	}
	defer s.Close()
	fmt.Fprintln(out, "正在同步该文件全部已分享的记忆。按 Ctrl+C 停止。")
	watchIndex(ctx, out, s.Sync)
	return nil
}

func watchIndex(ctx context.Context, out io.Writer, syncBatch func(context.Context, int) (int, error)) {
	const interval = 2 * time.Second
	delay := interval
	for ctx.Err() == nil {
		n, err := syncBatch(ctx, 64)
		if ctx.Err() != nil {
			return
		}
		if n > 0 {
			fmt.Fprintf(out, "本次确认 %d\n", n)
		}
		if err == nil {
			delay = interval
		} else {
			fmt.Fprintf(out, "同步失败，%v 后重试 · %v\n", delay, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		if err != nil {
			delay = min(delay*2, time.Minute)
		}
	}
}
