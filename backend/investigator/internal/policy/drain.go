// Package policy 用清单和观测离线评估操作，不调用执行器。
package policy

import (
	"errors"
	"slices"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/inventory"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

// DrainInput 由宿主组装。同名实例可以属于不同应用，调用方需先限定授权范围，
// 确保 Rows 是同一服务、同一清单版本的一批检查结果。
type DrainInput struct {
	Service  inventory.Service
	TargetID string
	Rows     []ops.InstanceReadiness
	Now      time.Time
}

// EvaluateDrain 只评估单服务摘除一个实例后的就绪副本数。
// 即使通过，仍需另行检查各网关、流量容量和变更授权。
func EvaluateDrain(in DrainInput) (ops.PolicyResult, error) {
	// 1. 先确认目标属于清单，观测不能增加服务成员。
	if err := in.Service.Validate(); err != nil {
		return ops.PolicyResult{}, err
	}
	if !ops.ValidResourceName(in.TargetID) {
		return ops.PolicyResult{}, errors.New("invalid drain target id")
	}
	if in.Now.IsZero() {
		return ops.PolicyResult{}, errors.New("missing drain evaluation time")
	}
	ids := make([]string, len(in.Service.Instances))
	for i, instance := range in.Service.Instances {
		ids[i] = instance.ID
	}
	if !slices.Contains(ids, in.TargetID) {
		return ops.PolicyResult{Decision: ops.DecisionDeny, Reason: "target_not_in_service"}, nil
	}

	// 2. 按同一时刻复核整批样本。只改副本，保留原始结果用于回放。
	probe := in.Service.Readiness
	if probe == nil {
		return ops.PolicyResult{Decision: ops.DecisionDeny, Reason: "probe_not_configured"}, nil
	}
	maxAge := time.Duration(probe.MaxAgeSeconds) * time.Second
	rows := slices.Clone(in.Rows)
	for i := range rows {
		rows[i].Result = rows[i].Result.AsOf(in.Now, maxAge)
	}
	summary, err := ops.SummarizeReadiness(ids, rows, in.Service.MinReady)
	if err != nil {
		return ops.PolicyResult{}, err
	}
	if slices.Contains(summary.UnknownIDs, in.TargetID) {
		return ops.PolicyResult{Decision: ops.DecisionDeny, Reason: "target_unknown"}, nil
	}
	if summary.Unknown > 0 {
		return ops.PolicyResult{Decision: ops.DecisionDeny, Reason: "incomplete_observations"}, nil
	}

	// 3. 目标在清单内且全员都有确定结论。此时不在未就绪名单才等于就绪。
	remaining := summary.Ready
	if !slices.Contains(summary.NotReadyIDs, in.TargetID) {
		remaining--
	}
	if remaining < summary.MinReady {
		return ops.PolicyResult{
			Decision: ops.DecisionDeny,
			Reason:   "below_min_ready",
			Risks:    []string{"reduced_availability"},
		}, nil
	}
	result := ops.PolicyResult{Decision: ops.DecisionAllow, Reason: "min_ready_met"}
	if remaining == summary.MinReady {
		result.Risks = []string{"no_spare_capacity"}
	}
	return result, nil
}
