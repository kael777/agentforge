package policy

import (
	"errors"
	"slices"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

// 同一份观测，只换目标或策略。组合后的 AllOf 也能传给 Policy。
func TestPolicies(t *testing.T) {
	capacity := DrainCapacity{}
	approval := RequireApproval{}
	for _, tc := range []struct {
		name     string
		rule     Policy
		target   string
		decision ops.Decision
		reason   string
		risks    []string
	}{
		{"capacity_only", capacity, "api-03",
			ops.DecisionAllow, "min_ready_met", []string{"no_spare_capacity"}},
		{"mandatory_approval", approval, "api-03",
			ops.DecisionRequireApproval, "manual_approval_required", nil},
		{"capacity_then_approval", AllOf{capacity, approval}, "api-03",
			ops.DecisionRequireApproval, "manual_approval_required", []string{"no_spare_capacity"}},
		{"approval_then_capacity", AllOf{approval, capacity}, "api-03",
			ops.DecisionRequireApproval, "manual_approval_required", []string{"no_spare_capacity"}},
		{"approval_then_deny", AllOf{approval, capacity}, "api-01",
			ops.DecisionDeny, "below_min_ready", []string{"reduced_availability"}},
		{"deny_then_approval", AllOf{capacity, approval}, "api-01",
			ops.DecisionDeny, "below_min_ready", []string{"reduced_availability"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := drainFixture()
			in.TargetID = tc.target
			got, err := tc.rule.Evaluate(in)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("目标 %s，决策 %s，原因 %s，风险 %v", in.TargetID, got.Decision, got.Reason, got.Risks)
			if got.Decision != tc.decision || got.Reason != tc.reason || !slices.Equal(got.Risks, tc.risks) {
				t.Errorf("得到 %+v，期望 %s %s %v", got, tc.decision, tc.reason, tc.risks)
			}
		})
	}
}

// 固定单条策略的输出，单独验证组合器的顺序、错误和风险处理。
type fixedPolicy struct {
	result ops.PolicyResult
	err    error
}

func (fixedPolicy) Name() string { return "fixed" }

func (p fixedPolicy) Evaluate(DrainInput) (ops.PolicyResult, error) {
	return p.result, p.err
}

func TestAllOfDenyStops(t *testing.T) {
	scope := fixedPolicy{result: ops.PolicyResult{Decision: ops.DecisionAllow, Reason: "scope_ok"}}
	window := fixedPolicy{result: ops.PolicyResult{Decision: ops.DecisionAllow, Reason: "within_window"}}
	gateway := fixedPolicy{result: ops.PolicyResult{
		Decision: ops.DecisionDeny,
		Reason:   "gateway_unknown",
		Risks:    []string{"no_spare_capacity", "traffic_uncertain"},
	}}
	// 前五条重现课堂案例。若拒绝后还调用第六条，本次评估就会报错。
	unreachable := fixedPolicy{err: errors.New("unexpected evaluation after deny")}
	rules := AllOf{scope, DrainCapacity{}, RequireApproval{}, window, gateway, unreachable}
	got, err := rules.Evaluate(drainFixture())
	if err != nil || got.Decision != ops.DecisionDeny || got.Reason != "gateway_unknown" ||
		!slices.Equal(got.Risks, []string{"no_spare_capacity", "traffic_uncertain"}) {
		t.Fatalf("拒绝应优先，保留已评估的风险且去重，得到 %+v, %v", got, err)
	}
}

func TestAllOfNestedPolicies(t *testing.T) {
	in := drainFixture()
	checks := AllOf{DrainCapacity{}, DrainCapacity{}}
	got, err := checks.Evaluate(in)
	if err != nil || !got.Allowed() || !slices.Equal(got.Risks, []string{"no_spare_capacity"}) {
		t.Fatalf("全部通过且风险应只列一次，得到 %+v, %v", got, err)
	}
	second := fixedPolicy{result: ops.PolicyResult{Decision: ops.DecisionRequireApproval, Reason: "other_review"}}
	got, err = (AllOf{checks, RequireApproval{}, second}).Evaluate(in)
	if err != nil || got.Decision != ops.DecisionRequireApproval || got.Reason != "manual_approval_required" ||
		!slices.Equal(got.Risks, []string{"no_spare_capacity"}) {
		t.Fatalf("同等级保留首个原因，嵌套策略仍保留风险，得到 %+v, %v", got, err)
	}
}

func TestAllOfFailsClosed(t *testing.T) {
	failed := errors.New("policy unavailable")
	unknown := fixedPolicy{result: ops.PolicyResult{Decision: "approved", Reason: "bad"}}
	noReason := fixedPolicy{result: ops.PolicyResult{Decision: ops.DecisionAllow}}
	for _, tc := range []struct {
		name  string
		rules AllOf
		cause error
	}{
		{"empty", AllOf{}, nil},
		{"unknown_decision", AllOf{DrainCapacity{}, unknown}, nil},
		{"missing_reason", AllOf{noReason}, nil},
		{"policy_error", AllOf{RequireApproval{}, fixedPolicy{err: failed}}, failed},
		{"nil_rule", AllOf{DrainCapacity{}, nil}, nil},
		{"typed_nil_rule", AllOf{(*DrainCapacity)(nil)}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.rules.Evaluate(drainFixture())
			if err == nil || got.Valid() || got.Allowed() {
				t.Fatalf("应返回错误，不能沿用之前的结果，得到 %+v, %v", got, err)
			}
			if tc.cause != nil && !errors.Is(err, tc.cause) {
				t.Errorf("需要保留原始错误，得到 %v", err)
			}
		})
	}
}
