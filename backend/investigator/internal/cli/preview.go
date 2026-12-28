package cli

import (
	"context"

	"github.com/kael777/agentforge/backend/investigator/internal/audit"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/policy"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

type preview struct {
	DryRun  bool                    `json:"dry_run"`
	ID      string                  `json:"id,omitempty"`
	Report  policy.EvaluationReport `json:"report"`
	partial bool
}

// 预演只产生报告。实例选择器指定摘流对象，容量计算仍检查同一服务的全部成员。
func (a App) preview(ctx context.Context, site source.Site, scope audit.Scope, o options) (preview, error) {
	svc, err := site.Select(o.service, o.instance)
	if err != nil {
		return preview{}, err
	}
	rows, err := site.Check(ctx, svc, "")
	if err != nil {
		return preview{}, err
	}
	in := policy.DrainInput{Service: svc, TargetID: o.instance, Rows: rows, Now: site.ObservedAt}
	p := preview{DryRun: true}
	for _, row := range rows {
		if row.Err != nil || row.Result.State == ops.ReadinessUnknown {
			p.partial = true
		}
	}
	rules := policy.AllOf{policy.DrainCapacity{}, policy.RequireApproval{}}
	if !o.record {
		p.Report, err = rules.EvaluateReport(in, policy.ModeFast)
		return p, err
	}
	plan := audit.Plan{Mode: policy.ModeFast}
	for _, rule := range rules {
		plan.Rules = append(plan.Rules, audit.Rule{Name: rule.Name()})
	}
	if err := ctx.Err(); err != nil {
		return preview{}, err
	}
	entry, err := audit.Record(a.History, scope, in, plan)
	p.ID, p.Report = entry.ID, entry.Report
	return p, err
}
