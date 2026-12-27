package ops

import (
	"encoding/json"
	"testing"
)

func TestDecisionValid(t *testing.T) {
	for _, tc := range []struct {
		decision Decision
		want     bool
	}{
		{"allow", true},
		{"require_approval", true},
		{"deny", true},
		{"", false},
		{"approved", false},
		{"break_glass", false},
		{"ALLOW", false},
		{"allow ", false},
	} {
		if got := tc.decision.Valid(); got != tc.want {
			t.Errorf("Decision(%q).Valid() = %t, want %t", tc.decision, got, tc.want)
		}
	}
}

func TestPolicyResult(t *testing.T) {
	for _, tc := range []struct {
		name        string
		result      PolicyResult
		wantValid   bool
		wantAllowed bool
	}{
		{
			name:        "read_only",
			result:      PolicyResult{Decision: DecisionAllow, Reason: "read_only"},
			wantValid:   true,
			wantAllowed: true,
		},
		{
			name: "waiting_for_human",
			result: PolicyResult{
				Decision: DecisionRequireApproval,
				Reason:   "production_change",
				Risks:    []string{"no_spare_capacity"},
			},
			wantValid:   true,
			wantAllowed: false,
		},
		{
			name: "below_min_ready",
			result: PolicyResult{
				Decision: DecisionDeny,
				Reason:   "below_min_ready",
				Risks:    []string{"reduced_availability"},
			},
			wantValid:   true,
			wantAllowed: false,
		},
		// 以下各行省略的两个 bool 都取 Go 零值 false。
		{name: "zero_value", result: PolicyResult{}},
		{name: "unknown_decision", result: PolicyResult{Decision: "approved", Reason: "read_only"}},
		{name: "missing_reason", result: PolicyResult{Decision: DecisionAllow}},
		{name: "blank_reason", result: PolicyResult{Decision: DecisionAllow, Reason: " \t"}},
		{
			name:   "blank_risk",
			result: PolicyResult{Decision: DecisionAllow, Reason: "read_only", Risks: []string{"partial_data", " "}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			valid, allowed := tc.result.Valid(), tc.result.Allowed()
			t.Logf("决策 %q，原因 %q，结果有效 %t，策略放行 %t", tc.result.Decision, tc.result.Reason, valid, allowed)
			if valid != tc.wantValid || allowed != tc.wantAllowed {
				t.Errorf("Valid() = %t, Allowed() = %t, want %t, %t", valid, allowed, tc.wantValid, tc.wantAllowed)
			}
		})
	}
}

func TestPolicyResultJSON(t *testing.T) {
	result := PolicyResult{
		Decision: DecisionDeny,
		Reason:   "below_min_ready",
		Risks:    []string{"reduced_availability"},
	}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["decision"]) != `"deny"` || string(fields["reason"]) != `"below_min_ready"` ||
		string(fields["risks"]) != `["reduced_availability"]` {
		t.Errorf("策略结论缺少决策、原因或风险，得到 %s", data)
	}
}
