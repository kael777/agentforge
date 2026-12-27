package ops

import "strings"

// Decision 表示一条策略对当前请求的结论。审批和紧急授权有各自的记录。
type Decision string

const (
	DecisionAllow           Decision = "allow"
	DecisionRequireApproval Decision = "require_approval"
	DecisionDeny            Decision = "deny"
)

// Valid 只检查决策值是否合法。拒绝和待审批都是合法结论。
func (d Decision) Valid() bool {
	return d == DecisionAllow || d == DecisionRequireApproval || d == DecisionDeny
}

// PolicyResult 保存一条策略的结论、原因码和可选风险码。
type PolicyResult struct {
	Decision Decision `json:"decision"`
	Reason   string   `json:"reason"`
	Risks    []string `json:"risks,omitempty"`
}

// Valid 检查决策值以及原因码和每个风险码是否非空，不判断规则是否用对。
func (r PolicyResult) Valid() bool {
	if !r.Decision.Valid() || strings.TrimSpace(r.Reason) == "" {
		return false
	}
	for _, risk := range r.Risks {
		if strings.TrimSpace(risk) == "" {
			return false
		}
	}
	return true
}

// Allowed 仅表示本条策略放行。只对可信策略引擎的输出调用，不能用它验证审批身份。
func (r PolicyResult) Allowed() bool {
	return r.Valid() && r.Decision == DecisionAllow
}
