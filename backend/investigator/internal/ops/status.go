package ops

// Status 汇总当前选择范围。详情按实例列出时不推断整个服务的剩余容量。
type Status struct {
	Revision int                      `json:"revision"`
	Health   ReadinessHealth          `json:"health"`
	Services map[string]ServiceStatus `json:"services"`
	Gateways *GatewayStatus           `json:"gateways,omitempty"`
}

type ServiceStatus struct {
	*ReadinessSummary
	Instances []InstanceReadiness `json:"instances,omitempty"`
}

type GatewayStatus struct {
	Expected         int      `json:"expected"`
	Observed         int      `json:"observed"`
	RoutesConsistent *bool    `json:"routes_consistent"`
	UnknownIDs       []string `json:"unknown_ids,omitempty"`
}

// Partial 与 Health 独立。已经确认容量不足的同时，也可能缺少另一项观测。
func (s Status) Partial() bool {
	if s.Gateways != nil && s.Gateways.Observed < s.Gateways.Expected {
		return true
	}
	for _, svc := range s.Services {
		if svc.ReadinessSummary != nil && svc.Unknown > 0 {
			return true
		}
		for _, row := range svc.Instances {
			if row.Result.State == ReadinessUnknown {
				return true
			}
		}
	}
	return false
}

// WorseHealth 用于合并服务和网关的判断，已确认的容量不足优先。
func WorseHealth(a, b ReadinessHealth) ReadinessHealth {
	for _, h := range []ReadinessHealth{HealthUnhealthy, HealthUnknown, HealthDegraded} {
		if a == h || b == h {
			return h
		}
	}
	return HealthHealthy
}
