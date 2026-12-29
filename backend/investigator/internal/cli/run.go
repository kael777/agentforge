// Package cli 将离线运维查询呈现为终端表格或版本化 JSON。
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/audit"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

type Reader interface {
	Allows(ops.Target) bool
	Load(context.Context, ops.Target) (source.Site, error)
}

type History interface {
	audit.Store
	Recent(audit.Scope) ([]audit.Summary, error)
}

type App struct {
	Reader  Reader
	History History
}

type problem struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type result struct {
	Version    int        `json:"schema_version"`
	Target     string     `json:"target,omitempty"`
	Source     string     `json:"source,omitempty"`
	ObservedAt *time.Time `json:"observed_at"`
	Status     string     `json:"status"`
	Data       any        `json:"data,omitempty"`
	Error      *problem   `json:"error,omitempty"`
}

func (r result) fail(exit int, code, message string) (result, int) {
	r.Status = "failed"
	r.Error = &problem{Code: code, Message: message}
	return r, exit
}

func (a App) Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if helpRequested(args) {
		fmt.Fprintln(stdout, usage)
		return 0
	}
	if len(args) == 0 {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	o, valid := parse(args)
	r := result{Version: 1, Status: "completed"}
	var exit int
	if !valid {
		r, exit = r.fail(2, "invalid_arguments", "参数无效，请用 af --help 查看示例")
	} else {
		r, exit = a.execute(ctx, o, r)
	}
	if o.json {
		if err := json.NewEncoder(stdout).Encode(r); err != nil {
			return 1
		}
	} else {
		if r.Data != nil {
			if err := writeText(stdout, r); err != nil {
				return 1
			}
		}
		if r.Error != nil {
			fmt.Fprintf(stderr, "%s  %s\n", r.Error.Code, r.Error.Message)
		}
	}
	return exit
}

func (a App) execute(ctx context.Context, o options, r result) (result, int) {
	if ctx.Err() != nil {
		return r.fail(130, "canceled", "操作已取消")
	}
	if !a.Reader.Allows(o.target) {
		return r.fail(1, "target_unavailable", "目标不可用，仅支持 demo/shop 和 demo/blog")
	}
	r.Target = o.target.Environment + "/" + o.target.App
	scope := audit.Scope{Actor: "student", Environment: o.target.Environment, App: o.target.App}
	if a.History == nil && (o.command == "audit" || o.command == "replay" || o.record) {
		return r.fail(1, "audit_unavailable", "本地审计目录不可用")
	}
	// 回放只验证目标范围，永远不读取当前清单或触发检查器。
	if o.command == "audit" || o.command == "replay" {
		r.Source = "audit"
		if o.command == "audit" {
			rows, err := a.History.Recent(scope)
			if err != nil {
				return r.fail(1, "audit_unavailable", "无法读取本地审计记录")
			}
			r.Data = rows
			return r, 0
		}
		replay, err := audit.Replay(a.History, scope, o.id)
		if errors.Is(err, audit.ErrNotFound) {
			return r.fail(1, "audit_not_found", "当前应用没有该记录")
		}
		if err != nil {
			return r.fail(1, "replay_failed", "无法回放，请核对记录完整性和版本")
		}
		r.Data = replay
		if !replay.Match {
			return r.fail(1, "replay_mismatch", "重算结果与原始报告不一致")
		}
		return r, 0
	}

	r.Source = "fixture"
	if o.command == "metrics" {
		return a.metrics(ctx, o, r)
	}
	site, err := a.Reader.Load(ctx, o.target)
	if err != nil {
		return r.queryError(ctx, err)
	}
	if o.command == "inventory" {
		r.Data = site.Topology
		return r, 0
	}
	r.ObservedAt = &site.ObservedAt
	if o.command == "drain" {
		p, err := a.preview(ctx, site, scope, o)
		if err != nil {
			return r.queryError(ctx, err)
		}
		r.Data = p
		if p.partial {
			r.Status = "partial"
			return r, 3
		}
		return r, 0
	}
	status, err := site.Status(ctx, o.service, o.instance, o.command == "check")
	if err != nil {
		return r.queryError(ctx, err)
	}
	r.Data = status
	if status.Partial() {
		r.Status = "partial"
		return r, 3
	}
	return r, 0
}

func (r result) queryError(ctx context.Context, err error) (result, int) {
	if ctx.Err() != nil {
		return r.fail(130, "canceled", "操作已取消")
	}
	if errors.Is(err, source.ErrSelection) {
		return r.fail(1, "selection_unavailable", "目标中找不到指定服务或实例")
	}
	if errors.Is(err, audit.ErrAppend) {
		return r.fail(1, "audit_unavailable", "未能保存预演，请检查本地审计文件")
	}
	return r.fail(1, "query_failed", "无法完成查询")
}
