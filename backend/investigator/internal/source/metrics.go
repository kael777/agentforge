package source

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

// 每个查询先核对当前权限与清单，再选择合成样本。
type Metrics struct {
	Sites interface {
		Allows(ops.Target) bool
		Load(context.Context, ops.Target) (Site, error)
	}
}

var errScope = errors.New("metrics scope unavailable or changed")

func (m Metrics) Bind(ctx context.Context, t ops.Target, window time.Duration) (ops.Scope, error) {
	if err := ctx.Err(); err != nil {
		return ops.Scope{}, err
	}
	if !m.Sites.Allows(t) || (window != 5*time.Minute && window != 15*time.Minute && window != time.Hour) {
		return ops.Scope{}, errScope
	}
	site, err := m.Sites.Load(ctx, t)
	if err != nil {
		return ops.Scope{}, err
	}
	svc, err := site.Select(site.Application.DefaultHTTPService, "")
	if err != nil || site.Application.ID != t.App || len(svc.Instances) > 32 || len(site.Gateways) > 32 || len(site.Gateways) == 0 {
		return ops.Scope{}, errScope
	}
	s := ops.Scope{
		Target: t.Environment + "/" + t.App, Service: svc.ID,
		GatewayIDs: slices.Clone(site.Gateways), Revision: site.Revision,
		StartUTC: site.ObservedAt.UTC().Add(-window), EndUTC: site.ObservedAt.UTC(),
	}
	for _, i := range svc.Instances {
		s.InstanceIDs = append(s.InstanceIDs, i.ID)
	}
	return s, nil
}

type samples struct{ api, gateways map[string]ops.Counts }

// 这组离线计数对应 demo 清单第 7 版。窗口是预先汇总的，不从就绪状态推算流量。
func (m Metrics) read(ctx context.Context, s ops.Scope) (samples, error) {
	t, err := ops.ParseTarget(s.Target)
	if err != nil {
		return samples{}, errScope
	}
	d := s.EndUTC.Sub(s.StartUTC)
	current, err := m.Bind(ctx, t, d)
	if err != nil {
		return samples{}, err
	}
	if current.Revision != s.Revision || current.Service != s.Service || !current.EndUTC.Equal(s.EndUTC) ||
		!slices.Equal(current.InstanceIDs, s.InstanceIDs) || !slices.Equal(current.GatewayIDs, s.GatewayIDs) {
		return samples{}, errScope
	}
	if s.Revision != 7 || s.Service != "api" || !s.EndUTC.Equal(time.Date(2026, 12, 26, 10, 15, 0, 0, time.UTC)) {
		return samples{}, errScope
	}
	data, ok := httpSamples[s.Target][d]
	if !ok {
		return samples{}, errScope
	}
	return data, nil
}

func (m Metrics) Overview(ctx context.Context, s ops.Scope) (ops.Overview, error) {
	data, err := m.read(ctx, s)
	if err != nil {
		return ops.Overview{}, err
	}
	api, a := summarize(s.InstanceIDs, data.api)
	gateways, g := summarize(s.GatewayIDs, data.gateways)
	if a.Observed != a.Expected || g.Observed != g.Expected {
		return ops.Overview{}, errors.New("incomplete HTTP sample")
	}
	return ops.Overview{Scope: s, API: api, Gateways: gateways}, nil
}

func (m Metrics) Scrape(ctx context.Context, s ops.Scope) (ops.Coverage, error) {
	data, err := m.read(ctx, s)
	if err != nil {
		return ops.Coverage{}, err
	}
	_, a := summarize(s.InstanceIDs, data.api)
	_, g := summarize(s.GatewayIDs, data.gateways)
	return ops.Coverage{Scope: s, Instances: a, Gateways: g}, nil
}

func summarize(ids []string, counts map[string]ops.Counts) (ops.Counts, ops.Sampling) {
	var total ops.Counts
	coverage := ops.Sampling{Expected: len(ids)}
	for _, id := range ids {
		row, ok := counts[id]
		if !ok {
			coverage.Missing = append(coverage.Missing, id)
			continue
		}
		coverage.Observed++
		total.Requests += row.Requests
		total.Errors5xx += row.Errors5xx
	}
	return total, coverage
}

var httpSamples = map[string]map[time.Duration]samples{
	"demo/shop": {
		5 * time.Minute: {
			api:      map[string]ops.Counts{"api-01": {Requests: 46}, "api-02": {}, "api-03": {Requests: 50}},
			gateways: map[string]ops.Counts{"gw-a": {Requests: 51}, "gw-b": {Requests: 45}},
		},
		15 * time.Minute: {
			api:      map[string]ops.Counts{"api-01": {Requests: 90}, "api-02": {Requests: 10, Errors5xx: 5}, "api-03": {Requests: 100}},
			gateways: map[string]ops.Counts{"gw-a": {Requests: 110, Errors5xx: 3}, "gw-b": {Requests: 90, Errors5xx: 2}},
		},
		time.Hour: {
			api:      map[string]ops.Counts{"api-01": {Requests: 360}, "api-02": {Requests: 140, Errors5xx: 14}, "api-03": {Requests: 400}},
			gateways: map[string]ops.Counts{"gw-a": {Requests: 480, Errors5xx: 8}, "gw-b": {Requests: 420, Errors5xx: 6}},
		},
	},
	"demo/blog": {
		5 * time.Minute:  blogSamples(12),
		15 * time.Minute: blogSamples(37),
		time.Hour:        blogSamples(153),
	},
}

func blogSamples(n int) samples {
	return samples{api: map[string]ops.Counts{"api-01": {Requests: n}}, gateways: map[string]ops.Counts{"gw-a": {Requests: n}}}
}
