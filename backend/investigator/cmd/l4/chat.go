package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/adkrun"
	"github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

// 两种会话存储对 CLI 暴露同一组操作。
type taskManager interface {
	Create(context.Context, adkrun.TaskKey, ops.Target, time.Duration) error
	State(context.Context, adkrun.TaskKey) (adkrun.TaskState, error)
	Summary(context.Context, adkrun.TaskKey) (adkrun.Summary, error)
	Remember(context.Context, adkrun.TaskKey) (int, error)
	Recall(context.Context, adkrun.TaskKey, string) ([]adkrun.MemoryHit, error)
	Forget(context.Context, adkrun.TaskKey) error
	Ask(context.Context, adkrun.TaskKey, string) (investigation.Result, error)
}

// 这两个名字只是课堂角色。真实服务必须从已认证的上下文取得身份。
func demoAllow(user string, target ops.Target) bool {
	return (source.Fixture{}).Allows(target) && (user == "kael" || (user == "alice" && target.App == "blog"))
}

func newTask(ctx context.Context, tasks taskManager, key adkrun.TaskKey, raw string) error {
	target, err := ops.ParseTarget(raw)
	if err != nil {
		return err
	}
	return tasks.Create(ctx, key, target, 15*time.Minute)
}

func ask(ctx context.Context, tasks taskManager, key adkrun.TaskKey, q string, out io.Writer) error {
	result, err := tasks.Ask(ctx, key, q)
	if err != nil {
		return err
	}
	st, err := tasks.State(ctx, key)
	if err != nil {
		return err
	}
	tool := "未调用工具"
	if len(result.Evidence) != 0 {
		tool = result.Evidence[0].Tool
	}
	fmt.Fprintf(out, "%s/%s · %s · 第 %d 问 · %s\n  %s\n  %s\n", key.UserID, key.TaskID, st.Target, st.Turns, tool, q, result.Proposal)
	return nil
}

func sessionDemo(ctx context.Context, out io.Writer) error {
	tasks := adkrun.NewTasks(offline{}, "offline", source.Metrics{Sites: source.Fixture{}}, demoAllow)
	for _, step := range []struct{ user, task, target, question string }{
		{"kael", "api", "demo/shop", "查采样覆盖"},
		{"kael", "blog", "demo/blog", "查 5xx"},
		{"alice", "api", "demo/blog", "查 5xx"},
		{"kael", "api", "", "现在呢？"},
	} {
		key := adkrun.TaskKey{UserID: step.user, TaskID: step.task}
		if step.target != "" {
			if err := newTask(ctx, tasks, key, step.target); err != nil {
				return err
			}
		}
		if err := ask(ctx, tasks, key, step.question, out); err != nil {
			return err
		}
	}
	return nil
}

func showSummary(out io.Writer, s adkrun.Summary) {
	if s.Through == 0 {
		fmt.Fprintln(out, "暂无已提交的摘要")
		return
	}
	fmt.Fprintf(out, "摘要覆盖至第 %d 问\n", s.Through)
	for _, f := range s.Facts {
		fmt.Fprintf(out, "  事实 · 第 %d 问 · %s · %s · 截至 %s · %s\n", f.Turn, f.Tool, f.EvidenceID, f.EndUTC.Format(time.RFC3339), f.Summary)
	}
	for _, h := range s.Hypotheses {
		fmt.Fprintf(out, "  假设（未核实） · 第 %d 问 · %s\n", h.Turn, h.Text)
	}
}

func describeHit(hit adkrun.MemoryHit) string {
	f := hit.Fact
	return fmt.Sprintf("来源 %s · 第 %d 问 · %s · %s · 截至 %s · %s", hit.TaskID, f.Turn, f.Tool, f.EvidenceID, f.EndUTC.Format(time.RFC3339), f.Summary)
}

func memoryCommand(ctx context.Context, tasks taskManager, key adkrun.TaskKey, line string, out io.Writer) error {
	if key.TaskID == "" {
		return errors.New("请先选择任务，使用 /new 或 /use")
	}
	switch line {
	case "/remember":
		n, err := tasks.Remember(ctx, key)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "已为其他同范围任务保留本问的 %d 条观测。\n", n)
	case "/forget":
		if err := tasks.Forget(ctx, key); err != nil {
			return err
		}
		fmt.Fprintln(out, "已撤回本任务分享的全部观测，原问答保留。")
	default:
		q, ok := strings.CutPrefix(line, "/recall")
		if !ok || !investigation.ValidQuestion(q) {
			return errors.New("用法 /remember、/recall 查询内容 或 /forget")
		}
		hits, err := tasks.Recall(ctx, key, strings.TrimSpace(q))
		if err != nil {
			return err
		}
		if len(hits) == 0 {
			fmt.Fprintln(out, "未找到相关历史观测。")
		}
		for _, hit := range hits {
			if hit.Index != "" {
				fmt.Fprintf(out, "向量来源 %s · ", hit.Index)
			}
			fmt.Fprintf(out, "向量相似度 %.3f · BM25 %.3f · RRF %.4f · 重排 %.3f · %s\n",
				hit.Score, hit.BM25, hit.RRF, hit.Final, describeHit(hit))
		}
	}
	return nil
}

func indexCommand(ctx context.Context, tasks taskManager, user, line string, out io.Writer) error {
	db, ok := tasks.(*adkrun.SQLiteTasks)
	if !ok {
		return errors.New("请指定 --db 和 --pg")
	}
	fields := strings.Fields(line)
	if fields[0] == "/retry" {
		usage := errors.New("用法 /retry 死信ID 版本号")
		if len(fields) != 3 {
			return usage
		}
		version, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil || version < 1 {
			return usage
		}
		if err := db.Redrive(ctx, fields[1], version); err != nil {
			return err
		}
		line = "/index"
	}
	switch line {
	case "/sync":
		n, err := db.Sync(ctx, 64)
		if err != nil {
			return fmt.Errorf("本次确认 %d，检查 /index 和 /dead · %w", n, err)
		}
		fmt.Fprintf(out, "本次确认 %d · ", n)
	case "/rebuild":
		if err := db.QueueRebuild(ctx); err != nil {
			return err
		}
		fmt.Fprint(out, "已重新排队，请用 /sync 投递 · ")
	case "/index":
	case "/dead":
		dead, err := db.DeadLetters(ctx)
		if err != nil {
			return err
		}
		if len(dead) == 0 {
			fmt.Fprintln(out, "暂无死信")
		}
		for _, d := range dead {
			fmt.Fprintf(out, "%s · v%d · 失败 %d 次 · %s · %s · 修复后 /retry %s %d\n", d.ID, d.Version, d.Attempts, d.Kind, time.Unix(d.FailedAt, 0).UTC().Format(time.RFC3339), d.ID, d.Version)
		}
		return nil
	case "/check", "/repair":
		r, err := db.Reconcile(ctx, line == "/repair")
		fmt.Fprintf(out, "已检查 %d · 缺失 %d · 落后 %d · 内容不符 %d · 远端领先 %d · 本地无效 %d · 重新排队 %d\n", r.Checked, r.Missing, r.Behind, r.Changed, r.Ahead, r.Invalid, r.Queued)
		if err != nil {
			return err
		}
	case "/stage":
		n, err := db.Stage(ctx, user, 16)
		fmt.Fprintf(out, "本批准备 %d · 继续 /stage 至本批为 0，再 /activate\n", n)
		if err != nil {
			return err
		}
	case "/activate":
		n, err := db.Activate(ctx, user)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "已切换 %d 条记忆，请用 /sync 同步 · ", n)
	default:
		return errors.New("该索引命令不接受额外参数")
	}
	pending, err := db.Pending(ctx)
	if err != nil {
		return err
	}
	dead, err := db.DeadCount(ctx)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "待同步 %d · 死信 %d\n", pending, dead)
	return nil
}

func chat(ctx context.Context, user, path string, in io.Reader, out io.Writer, opts ...adkrun.TaskOption) error {
	if user != "kael" && user != "alice" {
		return errors.New("离线练习仅提供 kael 和 alice 两个角色")
	}
	reader := source.Metrics{Sites: source.Fixture{}}
	var tasks taskManager
	if path == "" {
		tasks = adkrun.NewTasks(offline{}, "offline", reader, demoAllow)
	} else {
		db, err := adkrun.OpenSQLiteTasks(ctx, path, offline{}, "offline", reader, demoAllow, opts...)
		if err != nil {
			return err
		}
		defer db.Close()
		tasks = db
		fmt.Fprintln(out, "SQLite · 输入 /use 任务名 恢复已有任务。请勿输入密钥等敏感信息。")
	}
	key := adkrun.TaskKey{UserID: user}
	targets := "demo/blog"
	if user == "kael" {
		targets = "demo/shop|demo/blog"
	}
	fmt.Fprintln(out, "离线会话 ·", user, "· /new 任务名", targets, "· /use 任务名 · /state · /summary · /quit")
	fmt.Fprintln(out, "跨任务记忆 · /remember 保存本问观测 · /recall 关键词 · /forget 撤回本任务的分享")
	fmt.Fprintln(out, "试试「查 5xx」「查采样覆盖」「我们最开始想验证什么？」「上次查到什么？」「现在呢？」")
	scanner := bufio.NewScanner(in)
	for {
		fmt.Fprint(out, "> ")
		if !scanner.Scan() {
			return scanner.Err()
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		line := strings.TrimSpace(scanner.Text())
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "/quit":
			return nil
		case "/index", "/sync", "/rebuild", "/dead", "/retry", "/check", "/repair", "/stage", "/activate":
			if err := indexCommand(ctx, tasks, user, line, out); err != nil {
				fmt.Fprintln(out, err)
			}
		case "/remember", "/recall", "/forget":
			if err := memoryCommand(ctx, tasks, key, line, out); err != nil {
				fmt.Fprintln(out, err)
			}
		case "/summary":
			summary, err := tasks.Summary(ctx, key)
			if err != nil {
				fmt.Fprintln(out, err)
				continue
			}
			showSummary(out, summary)
		case "/new", "/use":
			// 切换失败时清空选择，防止下一问误查刚才的任务。
			key.TaskID = ""
			if (fields[0] == "/new" && len(fields) != 3) || (fields[0] == "/use" && len(fields) != 2) {
				fmt.Fprintln(out, "用法 /new 任务名 环境/应用 或 /use 任务名")
				continue
			}
			key.TaskID = fields[1]
			if fields[0] == "/new" {
				if err := newTask(ctx, tasks, key, fields[2]); err != nil {
					key.TaskID = ""
					fmt.Fprintln(out, err)
					continue
				}
			}
			fallthrough
		case "/state":
			st, err := tasks.State(ctx, key)
			if err != nil {
				key.TaskID = ""
				fmt.Fprintln(out, err)
				continue
			}
			fmt.Fprintf(out, "%s/%s · %s · %s · %s · 已提问 %d 次\n", user, key.TaskID, st.Target, st.Service, st.Window, st.Turns)
		default:
			switch {
			case strings.HasPrefix(line, "/"):
				fmt.Fprintln(out, "未知命令")
			case key.TaskID == "":
				fmt.Fprintln(out, "请先选择任务，使用 /new 或 /use")
			default:
				if err := ask(ctx, tasks, key, line, out); err != nil {
					fmt.Fprintln(out, err)
				}
			}
		}
	}
}
