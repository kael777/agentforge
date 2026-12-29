package cli

import (
	"flag"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

const usage = `af · AgentForge 离线运维 CLI

用法    af <命令> [选项] <目标>
目标    demo/shop 或 demo/blog
输出    在目标前加 --json 获取单个 JSON 对象

  inventory                                  查看网关、路由与实例清单
  metrics [--window 5m|15m|1h]              分层查看 HTTP 请求和 5xx 计数，默认 15m
  status [--service S [--instance I]]        汇总就绪状态
  check  [--service S [--instance I]]        逐实例检查内嵌样本
  drain --dry-run --service S --instance I   仅评估摘流，另加 --record 写入本机历史
  audit                                      列出最近 20 次本地预演
  replay --id ID                             按历史快照重新评估

示例    af status --json demo/shop
        af drain --dry-run --service api --instance api-01 demo/shop

只使用合成数据，不访问服务器、不执行摘流。`

type options struct {
	command, service, instance, id string
	target                         ops.Target
	window                         time.Duration
	json, record                   bool
}

func helpRequested(args []string) bool {
	if len(args) == 2 && slices.Contains([]string{"inventory", "metrics", "status", "check", "drain", "audit", "replay"}, args[0]) {
		args = args[1:]
	}
	return len(args) == 1 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h")
}

func parse(args []string) (options, bool) {
	var opt options
	// 即使后面的参数无效，也让 --json 的调用者收到结构化错误。
	flags := make(map[string]int)
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		key, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		flags[key]++
	}
	opt.json = flags["json"] > 0
	if len(args) < 2 {
		return opt, false
	}
	opt.command = args[0]
	fs := flag.NewFlagSet("af", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var dry, jsonMode bool
	fs.BoolVar(&jsonMode, "json", false, "")
	switch opt.command {
	case "inventory", "audit":
	case "metrics":
		fs.DurationVar(&opt.window, "window", 15*time.Minute, "")
	case "status", "check", "drain":
		fs.StringVar(&opt.service, "service", "", "")
		fs.StringVar(&opt.instance, "instance", "", "")
		if opt.command == "drain" {
			fs.BoolVar(&dry, "dry-run", false, "")
			fs.BoolVar(&opt.record, "record", false, "")
		}
	case "replay":
		fs.StringVar(&opt.id, "id", "", "")
	default:
		return opt, false
	}
	if fs.Parse(args[1:]) != nil || fs.NArg() != 1 {
		return opt, false
	}
	opt.json = jsonMode
	// 拒绝重复选项和空的选择器，避免 --service= 扩大查询范围。
	for _, count := range flags {
		if count != 1 {
			return opt, false
		}
	}
	for name, value := range map[string]string{"service": opt.service, "instance": opt.instance, "id": opt.id} {
		if flags[name] > 0 && !ops.ValidResourceName(value) {
			return opt, false
		}
	}
	switch {
	case opt.command == "metrics" && opt.window != 5*time.Minute && opt.window != 15*time.Minute && opt.window != time.Hour:
		return opt, false
	case opt.instance != "" && opt.service == "":
		return opt, false
	case opt.command == "drain" && (!dry || opt.instance == ""):
		return opt, false
	case opt.command == "replay" && opt.id == "":
		return opt, false
	}
	target, err := ops.ParseTarget(fs.Arg(0))
	opt.target = target
	return opt, err == nil
}
