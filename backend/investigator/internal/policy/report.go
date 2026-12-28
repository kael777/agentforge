package policy

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

type EvaluationMode string

const (
	ModeFast EvaluationMode = "fast" // 执行前检查，遇到拒绝或评估错误就停。
	ModeFull EvaluationMode = "full" // 离线诊断，继续收集其余规则的结论。
)

// RuleStatus 描述规则有没有算出结论。明确拒绝也属于 evaluated。
type RuleStatus string

const (
	RuleEvaluated RuleStatus = "evaluated"
	RuleSkipped   RuleStatus = "skipped"
	RuleFailed    RuleStatus = "failed"
)

// RuleResult 保留一条规则的运行状态和结论，底层 Go 错误不写入报告。
type RuleResult struct {
	Name      string           `json:"name"`
	Status    RuleStatus       `json:"status"`
	Result    ops.PolicyResult `json:"result,omitzero"`
	ErrorCode string           `json:"error_code,omitempty"`
	Duration  *time.Duration   `json:"duration_ns,omitempty"` // nil 表示没有计时，0 表示耗时低于时钟分辨率。
	Children  []RuleResult     `json:"children,omitempty"`
}

// EvaluationReport 以输入的评估时刻为准，耗时只用于观测，不参与决策。
// Results 按配置顺序排列。评估出错时保留明细，Final 无效。
type EvaluationReport struct {
	Mode        EvaluationMode   `json:"mode"`
	ServiceID   string           `json:"service_id"`
	TargetID    string           `json:"target_id"`
	EvaluatedAt time.Time        `json:"evaluated_at"`
	Final       ops.PolicyResult `json:"final,omitzero"`
	Results     []RuleResult     `json:"results"`
}

// EvaluateReport 在一次遍历中记录每条规则的结果，不为生成报告重新评估。
func (rules AllOf) EvaluateReport(in DrainInput, mode EvaluationMode) (EvaluationReport, error) {
	report := EvaluationReport{
		Mode: mode, ServiceID: in.Service.ID, TargetID: in.TargetID, EvaluatedAt: in.Now,
	}
	if mode != ModeFast && mode != ModeFull {
		return report, fmt.Errorf("invalid evaluation mode %q", mode)
	}
	var err error
	report.Results, err = rules.collect(in, mode, false)
	if err == nil {
		report.Final = combine(report.Results)
	}
	return report, err
}

// collect 也供子组调用。若父组已经停止，只记录规则名和跳过状态。
func (rules AllOf) collect(in DrainInput, mode EvaluationMode, stopped bool) ([]RuleResult, error) {
	if len(rules) == 0 {
		return nil, errors.New("no policies")
	}

	var failures []error
	rows := make([]RuleResult, 0, len(rules))
	for i, rule := range rules {
		row, err := evaluateRule(rule, in, mode, stopped)
		rows = append(rows, row)
		if err != nil {
			failures = append(failures, fmt.Errorf("policy %d (%s): %w", i+1, row.Name, err))
		}
		if mode == ModeFast && (err != nil || row.Result.Decision == ops.DecisionDeny) {
			stopped = true
		}
	}
	return rows, errors.Join(failures...)
}

func evaluateRule(rule Policy, in DrainInput, mode EvaluationMode, skip bool) (RuleResult, error) {
	row := RuleResult{Status: RuleSkipped}
	if missingPolicy(rule) {
		if skip {
			return row, nil
		}
		row.Status, row.ErrorCode = RuleFailed, "invalid_policy"
		return row, errors.New("missing policy")
	}
	row.Name = rule.Name()
	if ptr, ok := rule.(*AllOf); ok {
		rule = *ptr
	}
	group, isGroup := rule.(AllOf)
	if skip {
		if isGroup {
			row.Children, _ = group.collect(in, mode, true)
		}
		return row, nil
	}
	if strings.TrimSpace(row.Name) == "" {
		row.Status, row.ErrorCode = RuleFailed, "invalid_policy"
		return row, errors.New("missing policy name")
	}
	start := time.Now()
	var result ops.PolicyResult
	var err error
	if isGroup {
		// 直接调用组的 Evaluate 会退回快速模式，并丢失子规则的明细。
		nested, nestedErr := group.EvaluateReport(in, mode)
		row.Children = nested.Results
		result, err = nested.Final, nestedErr
	} else {
		result, err = rule.Evaluate(in)
	}
	elapsed := time.Since(start)
	row.Duration = &elapsed
	if err != nil {
		row.Status, row.ErrorCode = RuleFailed, "evaluation_failed"
		return row, err
	}
	if !result.Valid() {
		row.Status, row.ErrorCode = RuleFailed, "invalid_result"
		return row, errors.New("invalid policy result")
	}
	// 策略可能复用切片，记录快照时不能共享它的底层数组。
	result.Risks = slices.Clone(result.Risks)
	row.Status, row.Result = RuleEvaluated, result
	return row, nil
}

// combine 只处理有效结论。同级保留首个原因，风险按首次出现顺序去重。
func combine(rows []RuleResult) ops.PolicyResult {
	var chosen ops.PolicyResult
	var risks []string
	for _, row := range rows {
		if row.Status != RuleEvaluated {
			continue
		}
		got := row.Result
		if chosen.Decision == "" ||
			(chosen.Decision == ops.DecisionAllow && got.Decision == ops.DecisionRequireApproval) ||
			(chosen.Decision != ops.DecisionDeny && got.Decision == ops.DecisionDeny) {
			chosen = got
		}
		for _, risk := range got.Risks {
			if !slices.Contains(risks, risk) {
				risks = append(risks, risk)
			}
		}
	}
	chosen.Risks = risks
	return chosen
}
