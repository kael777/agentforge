package audit

import (
	"errors"
	"reflect"
	"slices"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/policy"
)

func (p Plan) compile() (policy.AllOf, error) {
	if p.Mode != policy.ModeFast && p.Mode != policy.ModeFull {
		return nil, errors.New("invalid evaluation mode")
	}
	return buildRules(p.Rules)
}

// 只接受当前版本中已知的只读规则。日志不能指定命令、程序或网络地址。
func buildRules(specs []Rule) (policy.AllOf, error) {
	if len(specs) == 0 {
		return nil, errors.New("empty policy group")
	}
	var rules policy.AllOf
	for _, spec := range specs {
		if spec.Name != (policy.AllOf{}).Name() && len(spec.Children) != 0 {
			return nil, errors.New("leaf policy has children")
		}
		switch spec.Name {
		case (policy.DrainCapacity{}).Name():
			rules = append(rules, policy.DrainCapacity{})
		case (policy.RequireApproval{}).Name():
			rules = append(rules, policy.RequireApproval{})
		case (policy.AllOf{}).Name():
			children, err := buildRules(spec.Children)
			if err != nil {
				return nil, err
			}
			rules = append(rules, children)
		default:
			return nil, errors.New("unknown audit policy")
		}
	}
	return rules, nil
}

type ReplayResult struct {
	ID         string                  `json:"id"`
	Original   policy.EvaluationReport `json:"original"`
	Recomputed policy.EvaluationReport `json:"recomputed"`
	Match      bool                    `json:"match"`
}

func load(store Store, scope Scope, id string) (Entry, error) {
	if !scope.valid() || !ops.ValidResourceName(id) {
		return Entry{}, errors.New("invalid audit lookup")
	}
	entry, err := store.Get(scope, id)
	if err != nil {
		return Entry{}, err
	}
	if entry.ID != id || entry.Scope != scope || entry.SchemaVersion != schemaVersion || entry.PolicyVersion != policyVersion {
		return Entry{}, errors.New("audit identity or version mismatch")
	}
	return entry, nil
}

// Replay 不接收检查器、当前清单或当前时间。回放结果仅用于诊断。
func Replay(store Store, scope Scope, id string) (ReplayResult, error) {
	entry, err := load(store, scope, id)
	if err != nil {
		return ReplayResult{}, err
	}
	s := entry.Snapshot
	rules, err := s.Plan.compile()
	if err != nil {
		return ReplayResult{}, err
	}
	in := policy.DrainInput{Service: s.Service, TargetID: s.TargetID, Now: s.EvaluatedAt}
	for _, sample := range s.Observations {
		row := ops.InstanceReadiness{InstanceID: sample.InstanceID, Result: ops.ReadinessResult{State: sample.State, ObservedAt: sample.ObservedAt}}
		if sample.Failed {
			// 就绪聚合只依赖错误是否存在，不需要重建错误的原文。
			row.Err = errors.New("recorded probe failure")
		}
		in.Rows = append(in.Rows, row)
	}
	report, err := rules.EvaluateReport(in, s.Plan.Mode)
	result := ReplayResult{ID: id, Original: entry.Report, Recomputed: report}
	entry.Report.Results = withoutTiming(entry.Report.Results)
	report.Results = withoutTiming(report.Results)
	result.Match = reflect.DeepEqual(entry.Report, report)
	return result, err
}

// 两次执行的耗时可以不同。复制明细树，保留报告内的原始计时。
func withoutTiming(rows []policy.RuleResult) []policy.RuleResult {
	out := slices.Clone(rows)
	for i := range out {
		out[i].Duration = nil
		out[i].Children = withoutTiming(out[i].Children)
	}
	return out
}
