package policy

import (
	"reflect"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

// Policy 评估同一个摘流请求。各条规则只读输入，不执行变更或发起审批。
type Policy interface {
	// Name 返回稳定的规则标识。即使跳过评估也会读取它，不应产生副作用。
	Name() string
	Evaluate(in DrainInput) (ops.PolicyResult, error)
}

// DrainCapacity 把第六课的容量判断接到统一接口上。
type DrainCapacity struct{}

func (DrainCapacity) Name() string { return "drain_capacity" }

func (DrainCapacity) Evaluate(in DrainInput) (ops.PolicyResult, error) {
	return EvaluateDrain(in)
}

// RequireApproval 由宿主在需要人工确认的流程中装入，只声明审批要求。
type RequireApproval struct{}

func (RequireApproval) Name() string { return "require_approval" }

func (RequireApproval) Evaluate(_ DrainInput) (ops.PolicyResult, error) {
	return ops.PolicyResult{Decision: ops.DecisionRequireApproval, Reason: "manual_approval_required"}, nil
}

// AllOf 将多条强制规则组合成一条 Policy。规则和顺序由宿主选定。
type AllOf []Policy

func (AllOf) Name() string { return "all_of" }

// Evaluate 保留第七课的调用方式。只需要最终结论时，默认快速拒绝。
func (rules AllOf) Evaluate(in DrainInput) (ops.PolicyResult, error) {
	report, err := rules.EvaluateReport(in, ModeFast)
	return report.Final, err
}

// 接口中装着一个空指针时，rule != nil 仍成立。
func missingPolicy(rule Policy) bool {
	if rule == nil {
		return true
	}
	v := reflect.ValueOf(rule)
	switch v.Kind() {
	case reflect.Pointer, reflect.Func, reflect.Slice, reflect.Map, reflect.Chan:
		return v.IsNil()
	default:
		return false
	}
}
