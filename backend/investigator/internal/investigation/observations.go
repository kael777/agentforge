package investigation

import (
	"fmt"
	"slices"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

// Fact 是模型能看到的观测投影。ID 来自本次运行的账本。
type Fact struct {
	ID      string `json:"id"`
	Tool    string `json:"tool"`
	Signal  string `json:"signal"`
	Summary string `json:"summary"`
}

type observations struct {
	book  ledger
	facts []Fact
	http  ops.Overview // 保留原始分母，核对下钻结果
}

func (s *observations) signal(tool string) string {
	for _, f := range s.facts {
		if f.Tool == tool {
			return f.Signal
		}
	}
	return ""
}

func (s *observations) class() string {
	if s.signal("http_overview") == "rate" {
		return "429"
	}
	return "5xx"
}

func validSampling(c ops.Sampling, ids []string) bool {
	if c.Expected < 1 || c.Observed < 0 || c.Observed > c.Expected {
		return false
	}
	if ids == nil { // 对外读数只复核分子分母，不传递缺采实例名称。
		return len(c.Missing) == 0
	}
	if c.Expected != len(ids) || len(c.Missing) != c.Expected-c.Observed {
		return false
	}
	for i, id := range c.Missing {
		if !slices.Contains(ids, id) || slices.Contains(c.Missing[:i], id) {
			return false
		}
	}
	return true
}

func validHTTP(c ops.Counts) bool { return c.Errors5xx >= 0 && c.Errors5xx <= c.Requests }

// 只有工具协议、数值关系和范围都通过，才有资格取得 E 编号。
func (s *observations) accept(tool, content string, claim *Delegation) error {
	if len(content) > maxResult {
		return errLimit
	}
	f, err := s.derive(tool, []byte(content), false)
	if err != nil {
		return err
	}
	// 由宿主从原始结果独立计算信号。专家不能直接给证据编号或替换结果。
	if claim != nil && claim.Signal != f.Signal {
		return errDelegation
	}
	if _, err := s.book.add(tool, content); err != nil {
		return err
	}
	f.ID = s.book.items[len(s.book.items)-1].ID
	s.facts = append(s.facts, f)
	return nil
}

// derive 从读数计算事实，不接受模型给出的数值和描述。
func (s *observations) derive(tool string, data []byte, public bool) (Fact, error) {
	f := Fact{Tool: tool}
	var http ops.Overview
	switch tool {
	case "scrape_status":
		var c ops.Coverage
		if !decodeReading(data, &c, public) || !validSampling(c.Instances, s.book.scope.InstanceIDs) || !validSampling(c.Gateways, s.book.scope.GatewayIDs) {
			return Fact{}, errTool
		}
		i, g := c.Instances, c.Gateways
		f.Signal = "complete"
		if i.Observed < i.Expected || g.Observed < g.Expected {
			f.Signal = "gap"
		}
		f.Summary = fmt.Sprintf("采样覆盖 API %d/%d，网关 %d/%d", i.Observed, i.Expected, g.Observed, g.Expected)
	case "http_overview":
		if !decodeReading(data, &http, public) || !validHTTP(http.API) || !validHTTP(http.Gateways) {
			return Fact{}, errTool
		}
		a, g, t := http.API, http.Gateways, http.Trend
		f.Summary = fmt.Sprintf("API %d/%d 次 5xx，网关 %d/%d 次 5xx", a.Errors5xx, a.Requests, g.Errors5xx, g.Requests)
		switch {
		case a.Requests == 0 && t == nil:
			f.Signal = "idle"
			f.Summary = fmt.Sprintf("API 无请求，网关共 %d 次请求，%d 次 5xx", g.Requests, g.Errors5xx)
		case t == nil:
			f.Signal = "missing"
		case a.Requests == 0 || t.RateLimited < 0 || t.RateLimited > a.Requests-a.Errors5xx || t.P95MS < 0 || t.PreviousMS < 0:
			return Fact{}, errTool
		default:
			f.Signal = "traffic"
			if t.RateLimited > 0 {
				f.Signal = "rate"
				if a.Errors5xx > 0 {
					f.Signal = "mixed"
				}
			}
			f.Summary += fmt.Sprintf("，API 有 %d 次 429，P95 %d → %d ms", t.RateLimited, t.PreviousMS, t.P95MS)
		}
	case "route_breakdown":
		var r ops.LoginRoute
		maxErrors := s.http.API.Errors5xx
		if s.class() == "429" {
			maxErrors = s.http.Trend.RateLimited
		}
		if !decodeReading(data, &r, public) || r.Class != s.class() || r.Errors < 0 || r.Errors > r.Requests || r.Errors > maxErrors ||
			r.Requests > s.http.API.Requests || r.Requests-r.Errors > s.http.API.Requests-maxErrors || r.PreviousMS < 0 || r.P95MS < 0 {
			return Fact{}, errTool
		}
		f.Summary = fmt.Sprintf("登录路由 %d/%d 次 %s，P95 %d → %d ms", r.Errors, r.Requests, r.Class, r.PreviousMS, r.P95MS)
		switch {
		case r.Requests == 0:
			f.Signal = "idle"
			f.Summary = "登录路由无请求"
		case r.Class == "429" && r.Errors > 0:
			f.Signal = "rate"
		case r.Errors > 0 || r.P95MS > r.PreviousMS:
			f.Signal = "degraded"
		default:
			f.Signal = "quiet"
		}
	case "error_signals":
		var v ops.Signals
		if !decodeReading(data, &v, public) || v.Timeouts < 0 || v.RateLimits < 0 {
			return Fact{}, errTool
		}
		rate := s.signal("route_breakdown") == "rate"
		if rate && v.Timeouts != 0 || !rate && v.RateLimits != 0 || !v.Covered && (v.Timeouts != 0 || v.RateLimits != 0) {
			return Fact{}, errTool
		}
		f.Signal = "none"
		switch {
		case !v.Covered:
			f.Signal, f.Summary = "missing", "日志采集不完整，无法判断事件数量"
		case rate:
			if v.RateLimits > 0 {
				f.Signal = "rate"
			}
			f.Summary = fmt.Sprintf("观察到 %d 条限流事件", v.RateLimits)
		default:
			if v.Timeouts > 0 {
				f.Signal = "timeout"
			}
			f.Summary = fmt.Sprintf("观察到 %d 条数据库超时事件", v.Timeouts)
		}
	case "db_pool":
		var v ops.Pool
		if !decodeReading(data, &v, public) || v.Waits < 0 || v.PreviousWaits < 0 {
			return Fact{}, errTool
		}
		f.Signal = "not_rising"
		if v.Waits > v.PreviousWaits {
			f.Signal = "rising"
		}
		f.Summary = fmt.Sprintf("全服务连接池等待 %d → %d 次", v.PreviousWaits, v.Waits)
	case "backup_freshness":
		var v ops.Backup
		if !decodeReading(data, &v, public) || v.State != "fresh" && v.State != "stale" && v.State != "unknown" {
			return Fact{}, errTool
		}
		f.Signal, f.Summary = v.State, "备份时效 "+v.State
	default:
		return Fact{}, errTool
	}
	if tool == "http_overview" {
		s.http = http
	}
	return f, nil
}
