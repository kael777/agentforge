package approval

import (
	"context"
	"encoding/json"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/policy"
)

// 比较稳定字段。采样时刻需要变新，不能将它放进比较内容。
type snapshot struct {
	inventory, states                       string
	revision, gateways, remaining, minReady int
	observed                                time.Time
	maxAge                                  time.Duration
}

func (s snapshot) fresh(now time.Time) bool {
	return s.maxAge > 0 && !s.observed.IsZero() && !s.observed.After(now) && now.Sub(s.observed) <= s.maxAge
}

// inspect 每次都从宿主选定的源取样，不接收提案提供的状态或策略结论。
func (l *Lab) inspect(ctx context.Context, p Plan) (snapshot, string) {
	var s snapshot
	if ctx.Err() != nil {
		return s, "cancelled"
	}
	target, err := ops.ParseTarget(p.Target)
	if err != nil || target.Environment != "demo" || target.App != "shop" || p.Service != "api" || p.Instance != "api-02" || p.Action != "restart" {
		return s, "scope_denied"
	}
	if l.read == nil {
		return s, "source_unavailable"
	}
	site, err := l.read(ctx, target)
	if ctx.Err() != nil {
		return s, "cancelled"
	}
	if err != nil {
		return s, "source_unavailable"
	}
	if site.Application.ID != target.App || site.Revision <= 0 || site.Application.Validate() != nil {
		return s, "invalid_inventory"
	}
	svc, err := site.Select(p.Service, p.Instance)
	if err != nil || svc.Readiness == nil {
		return s, "invalid_inventory"
	}
	// 两个网关都要有当前路由确认。未知、重复或缺失均停止。
	seen := make(map[string]bool)
	for _, g := range site.Gateways {
		if !ops.ValidResourceName(g) || seen[g] || !site.RoutesOK[g] {
			return s, "gateway_unavailable"
		}
		seen[g] = true
	}
	if !seen["gw-a"] || !seen["gw-b"] {
		return s, "gateway_unavailable"
	}
	rows, err := site.Check(ctx, svc, "")
	if ctx.Err() != nil {
		return s, "cancelled"
	}
	if err != nil {
		return s, "check_failed"
	}
	now := l.now()
	s.observed, s.maxAge = site.ObservedAt, time.Duration(svc.Readiness.MaxAgeSeconds)*time.Second
	if !s.fresh(now) {
		return s, "stale_observation"
	}
	in := policy.DrainInput{Service: svc, TargetID: p.Instance, Rows: rows, Now: now}
	// 以重启期间该副本不可用为前提，复用摘流容量规则。审批不能覆盖 deny。
	result, err := policy.EvaluateDrain(in)
	if err != nil {
		return s, "check_failed"
	}
	for _, row := range rows {
		if row.InstanceID != p.Instance && row.Result.State == ops.ReadinessReady {
			s.remaining++
		}
	}
	s.revision, s.minReady, s.gateways = site.Revision, svc.MinReady, len(site.Gateways)
	if !result.Allowed() {
		return s, result.Reason
	}
	topology, err := json.Marshal(site.Topology)
	if err != nil {
		return s, "invalid_inventory"
	}
	states, err := json.Marshal(site.States[p.Service])
	if err != nil {
		return s, "check_failed"
	}
	s.inventory, s.states = string(topology), string(states)
	return s, ""
}
