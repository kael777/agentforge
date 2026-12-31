package report

import inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"

// 每个事实键同时限定结论强度、必需证据和可公开的文本。
// db_root_cause 和 recovered 是可表达的提议，现有工具无法证明它们。
type rules struct {
	statements map[string]Statement
	mandatory  []string
	next       string
}

func derive(s inv.Snapshot) rules {
	r := rules{statements: map[string]Statement{}, next: "trace"}
	var timeout, pool string
	for _, f := range s.Facts {
		add := func(kind, key, text string) {
			r.statements[key] = Statement{Claim{kind, key, []string{f.ID}}, text}
			if kind == "counterevidence" || kind == "unchecked" {
				r.mandatory = append(r.mandatory, key)
			}
		}
		switch f.Tool {
		case "scrape_status":
			if f.Signal == "gap" {
				add("unchecked", "sampling_gap", f.Summary+"，采样有缺口。")
			}
		case "http_overview":
			if f.Signal == "idle" {
				add("confirmed", "api_idle", f.Summary)
			} else if f.Signal != "missing" && s.Conclusion.Verdict != "insufficient" {
				add("ruled_out", "api_has_traffic", "已排除 API 整个窗口没有请求。"+f.Summary)
			}
		case "route_breakdown":
			switch f.Signal {
			case "degraded":
				add("confirmed", "login_degraded", f.Summary)
			case "quiet":
				add("confirmed", "login_quiet", f.Summary+"。仅限本窗口，不证明已经恢复。")
			case "idle":
				add("confirmed", "login_idle", f.Summary)
			case "rate":
				add("confirmed", "login_429", f.Summary)
			}
		case "error_signals":
			switch f.Signal {
			case "timeout":
				timeout = f.ID
				add("confirmed", "db_timeout", f.Summary)
			case "rate":
				add("confirmed", "rate_events", f.Summary)
			case "missing":
				add("unchecked", "logs_missing", f.Summary)
			}
		case "db_pool":
			if f.Signal == "rising" {
				pool = f.ID
				add("confirmed", "pool_waits_rising", f.Summary)
			} else {
				add("counterevidence", "pool_not_rising", f.Summary+"，削弱了全服务连接池压力上升的假设。")
			}
		case "backup_freshness":
			switch f.Signal {
			case "unknown":
				add("unchecked", "backup_unknown", "缺少可判断时效的备份记录。")
			case "fresh":
				add("confirmed", "backup_fresh", "最近一次成功备份在时效内。")
			case "stale":
				add("confirmed", "backup_stale", "最近一次成功备份已超期。")
			}
		}
	}
	// 两类信号缺一不可。复用 L5 的交叉验证，只允许“候选原因”这一强度。
	if s.Conclusion.Verdict == "possible" && timeout != "" && pool != "" {
		r.statements["pool_pressure"] = Statement{Claim{"hypothesis", "pool_pressure", []string{timeout, pool}}, s.Conclusion.Reason}
	}
	switch {
	case s.Goal == inv.Backup:
		r.next = "backup"
	case s.Conclusion.Verdict == "insufficient":
		r.next = "sampling"
	case s.Conclusion.Verdict == "no_traffic":
		r.next = "traffic"
	case s.Conclusion.Verdict == "no_signal":
		r.next = "reproduce"
	case r.statements["logs_missing"].Kind != "":
		r.next = "logs"
	case r.statements["login_429"].Kind != "":
		r.next = "rate"
	}
	return r
}
