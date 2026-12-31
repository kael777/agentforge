package investigation

// Assessment 把是否继续与业务判断分开。stop 也可能表示证据不足。
type Assessment struct {
	Decision string   `json:"decision"`
	Verdict  string   `json:"verdict"`
	Reason   string   `json:"reason"`
	Next     string   `json:"next"`
	Refs     []string `json:"refs"`
	Supports []string `json:"supports,omitempty"`
	Against  []string `json:"against,omitempty"`
	Gaps     []string `json:"gaps,omitempty"`
}

func (s *observations) assessment(verdict, reason, next string) Assessment {
	a := Assessment{Decision: "stop", Verdict: verdict, Reason: reason, Next: next}
	if verdict == "pending" {
		a.Decision = "replan"
	}
	for _, f := range s.facts {
		a.Refs = append(a.Refs, f.ID)
		// 分母和采样范围提供背景。只标记与当前假设有关的线索，不按数量投票。
		switch f.Signal {
		case "missing", "gap", "idle", "unknown":
			a.Gaps = append(a.Gaps, f.ID)
		case "timeout", "rising", "stale", "fresh":
			a.Supports = append(a.Supports, f.ID)
		case "rate":
			if f.Tool != "http_overview" {
				a.Supports = append(a.Supports, f.ID)
			}
		case "not_rising":
			a.Against = append(a.Against, f.ID)
		}
	}
	return a
}

// review 只读取已入账的事实，不调用模型和工具。缺采样、无流量和反证有不同含义。
func (s *observations) review(goal Goal) Assessment {
	if goal == Backup {
		switch s.signal("backup_freshness") {
		case "stale":
			return s.assessment("stale", "最近一次成功备份已超期。", "核对定时任务和存储，另做恢复演练。")
		case "fresh":
			return s.assessment("fresh", "备份在时效内，尚未验证可恢复性。", "核对最近一次恢复演练记录。")
		default:
			return s.assessment("unknown", "缺少备份时效记录。", "检查备份记录的采集链路。")
		}
	}
	coverage, http := s.signal("scrape_status"), s.signal("http_overview")
	switch {
	case coverage == "gap" || http == "missing":
		return s.assessment("insufficient", "采样或趋势数据不完整，无法判断服务是否恢复。", "先补齐缺失的观测。")
	case coverage == "" || http == "":
		return s.assessment("pending", "还缺少基础观测。", "补齐采样覆盖与 HTTP 总览。")
	case http == "idle":
		return s.assessment("no_traffic", "API 没有请求，无法据此判断恢复。", "确认流量是否到达网关和 API。")
	case http == "mixed":
		return s.assessment("inconclusive", "同时出现 429 和 5xx，单个路由分组不能覆盖两种现象。", "分别核对两类请求样本。")
	}
	route, logs, pool := s.signal("route_breakdown"), s.signal("error_signals"), s.signal("db_pool")
	switch route {
	case "":
		return s.assessment("pending", "总览没有区分路由，还不能归因到登录。", "核对登录路由的请求量、状态码和 P95。")
	case "idle":
		return s.assessment("no_traffic", "登录路由没有请求。", "确认复现时间与路由。")
	case "quiet":
		return s.assessment("no_signal", "窗口内未见所查登录错误或 P95 上升，不能据此宣布恢复。", "核对报障时间与用户侧样本。")
	case "rate":
		if logs == "" {
			return s.assessment("pending", "登录路由出现 429。", "查限流事件，核对是否有独立佐证。")
		}
		if logs == "rate" {
			return s.assessment("observed_429", "登录 429 与限流事件同时出现，尚未定位触发规则。", "按请求 ID 核对网关与应用限流规则。")
		}
		return s.assessment("inconclusive", "登录出现 429，缺少限流事件佐证。", "核对日志覆盖及限流规则。")
	}
	switch {
	case logs == "missing":
		return s.assessment("inconclusive", "缺少日志覆盖，不能将未采集解释为零次超时。", "恢复日志采集后再核对超时样本。")
	case logs == "timeout" && pool == "":
		return s.assessment("pending", "超时事件也可能来自慢 SQL，尚不能归因到连接池。", "核对全服务连接池等待是否同步上升。")
	case logs == "" || pool == "":
		return s.assessment("pending", "登录异常的原因待验证。", "交叉检查超时事件与连接池等待。")
	case pool == "not_rising":
		return s.assessment("weakened", "全服务连接池等待没有增加，削弱了连接池压力上升的假设。", "用请求链路区分慢 SQL、网络等待与局部实例拥塞。")
	case logs != "timeout":
		return s.assessment("inconclusive", "连接池等待增加，但缺少数据库超时事件佐证。", "按实例核对等待和请求链路。")
	default:
		return s.assessment("possible", "数据库超时和全服务连接池等待上升同时出现，连接池压力是候选原因。聚合数据无法证明单次登录失败的原因。", "用同一请求的 trace 核对获取连接的耗时。")
	}
}
