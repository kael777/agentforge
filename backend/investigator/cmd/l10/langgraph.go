package main

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
)

//go:embed agent.py
var pythonScript string

func defaultPython() string {
	if path := os.Getenv("AF_L10_PYTHON"); path != "" {
		return path
	}
	rel := filepath.Join(".venv", "bin", "python")
	if runtime.GOOS == "windows" {
		rel = filepath.Join(".venv", "Scripts", "python.exe")
	}
	path := filepath.Join("cmd", "l10", rel)
	if _, err := os.Stat(path); err != nil {
		return rel
	}
	return path
}

// 一个进程服务一批串行任务。只有无状态的已编译图跨任务复用。
type worker struct {
	cmd    *exec.Cmd
	input  io.WriteCloser
	output *bufio.Reader
	mu     sync.Mutex
	id     int
}

func newPython(ctx context.Context, bin string) (*worker, error) {
	return startWorker(ctx, bin, pythonScript)
}

func startWorker(ctx context.Context, bin, script string) (*worker, error) {
	// 不传模型密钥、代理和 tracing 环境变量。-I 隔离本地模块搜索路径。
	cmd := exec.CommandContext(ctx, bin, "-I", "-B", "-u", "-c", script)
	cmd.Env = []string{"LANGSMITH_TRACING=false", "LANGCHAIN_TRACING_V2=false"}
	for _, key := range []string{"SYSTEMROOT", "WINDIR", "TEMP", "TMP", "PATH", "LANG", "LC_ALL"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	w := &worker{cmd: cmd, input: input, output: bufio.NewReaderSize(output, 4096)}
	timer := time.AfterFunc(90*time.Second, w.kill)
	ready, err := w.output.ReadSlice('\n')
	if !timer.Stop() || err != nil || string(ready) != "ready\n" && string(ready) != "ready\r\n" {
		w.Close()
		return nil, errors.New("LangGraph startup failed")
	}
	return w, nil
}

func (w *worker) kill() { _ = w.cmd.Process.Kill() }

func (w *worker) Close() {
	_ = w.input.Close()
	timer := time.AfterFunc(2*time.Second, w.kill)
	_ = w.cmd.Wait()
	timer.Stop()
}

type frame struct {
	Run int `json:"run"`
	inv.Step
}

func (w *worker) Drive(ctx context.Context, next inv.Advance) (result error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	// 取消时要能唤醒阻塞的管道读取。损坏的对话不能交给下一次调查。
	stop := context.AfterFunc(ctx, w.kill)
	defer func() {
		stop()
		if ctx.Err() != nil {
			result = ctx.Err()
		}
	}()
	w.id++
	if _, err := fmt.Fprintf(w.input, "{\"run\":%d}\n", w.id); err != nil {
		return err
	}
	var hostErr error
	for range maxSteps + 1 {
		line, err := w.output.ReadSlice('\n')
		var msg frame
		if err != nil || json.Unmarshal(line, &msg, json.RejectUnknownMembers(true)) != nil || msg.Run != w.id {
			break
		}
		if msg.Node == "done" && msg.Round == 0 && len(msg.Tools) == 0 {
			return hostErr
		}
		if hostErr != nil || msg.Round < 1 || msg.Round > 5 {
			break
		}
		switch msg.Node {
		case "tools":
			if len(msg.Tools) < 1 || len(msg.Tools) > 2 {
				w.kill()
				return errDriver
			}
		case "plan", "review":
			if len(msg.Tools) != 0 {
				w.kill()
				return errDriver
			}
		default:
			w.kill()
			return errDriver
		}
		reply, err := next(msg.Step)
		if err != nil {
			// 只发送终止标记。宿主保留具体原因，Python 不接收错误正文。
			hostErr = err
			reply = inv.Transition{Decision: "abort"}
		}
		data, err := json.Marshal(reply)
		if err != nil {
			break
		}
		if _, err = w.input.Write(append(data, '\n')); err != nil {
			break
		}
	}
	w.kill()
	return errDriver
}
