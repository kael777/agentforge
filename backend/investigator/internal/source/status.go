package source

import (
	"context"
	"errors"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/inventory"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

var ErrSelection = errors.New("service or instance unavailable")

// Select 确认成员归属。预演摘流时必须保留目标所在服务的全部副本。
func (s Site) Select(service, instance string) (inventory.Service, error) {
	for _, svc := range s.Application.Services {
		if svc.ID != service {
			continue
		}
		for _, i := range svc.Instances {
			if instance == "" || instance == i.ID {
				return svc, nil
			}
		}
	}
	return inventory.Service{}, ErrSelection
}

// Status 聚合给定范围。只看单个实例时不返回同服务的其他实例和全站网关。
func (s Site) Status(ctx context.Context, service, instance string, detail bool) (ops.Status, error) {
	if err := ctx.Err(); err != nil {
		return ops.Status{}, err
	}
	services := s.Application.Services
	if service != "" || instance != "" {
		svc, err := s.Select(service, instance)
		if err != nil {
			return ops.Status{}, err
		}
		services = []inventory.Service{svc}
	}
	result := ops.Status{Revision: s.Revision, Health: ops.HealthHealthy, Services: make(map[string]ops.ServiceStatus)}
	for _, svc := range services {
		rows, err := s.Check(ctx, svc, instance)
		if err != nil {
			return ops.Status{}, err
		}
		var view ops.ServiceStatus
		if detail || instance != "" {
			view.Instances = rows
		}
		if instance != "" {
			switch rows[0].Result.State {
			case ops.ReadinessNotReady:
				result.Health = ops.HealthUnhealthy
			case ops.ReadinessUnknown:
				result.Health = ops.HealthUnknown
			}
		} else {
			ids := make([]string, len(svc.Instances))
			for i, m := range svc.Instances {
				ids[i] = m.ID
			}
			summary, err := ops.SummarizeReadiness(ids, rows, svc.MinReady)
			if err != nil {
				return ops.Status{}, err
			}
			view.ReadinessSummary = &summary
			result.Health = ops.WorseHealth(result.Health, summary.Health)
		}
		result.Services[svc.ID] = view
	}
	if service == "" {
		g := &ops.GatewayStatus{Expected: len(s.Gateways)}
		consistent := true
		for _, id := range s.Gateways {
			ok, found := s.RoutesOK[id]
			if !found {
				g.UnknownIDs = append(g.UnknownIDs, id)
				continue
			}
			g.Observed++
			consistent = consistent && ok
		}
		if !consistent || g.Observed == g.Expected {
			g.RoutesConsistent = &consistent
		}
		if !consistent {
			result.Health = ops.HealthUnhealthy
		}
		if g.Observed < g.Expected {
			result.Health = ops.WorseHealth(result.Health, ops.HealthUnknown)
		}
		result.Gateways = g
	}
	return result, nil
}

// Check 只从所属站点的样本构造检查器，端口和域名都是展示数据。
func (s Site) Check(ctx context.Context, svc inventory.Service, instance string) ([]ops.InstanceReadiness, error) {
	if svc.Readiness == nil {
		return nil, errors.New("missing readiness configuration")
	}
	var tasks []ops.ReadinessTask
	for _, m := range svc.Instances {
		if instance != "" && m.ID != instance {
			continue
		}
		var checker FakeChecker
		if state, ok := s.States[svc.ID][m.ID]; ok {
			checker.Result = ops.ReadinessResult{State: state, ObservedAt: &s.ObservedAt}
		}
		tasks = append(tasks, ops.ReadinessTask{InstanceID: m.ID, Checker: checker})
	}
	if len(tasks) == 0 {
		return nil, ErrSelection
	}
	return ops.CheckReadinessBatchAt(ctx, tasks, 2, time.Duration(svc.Readiness.MaxAgeSeconds)*time.Second, s.ObservedAt)
}
