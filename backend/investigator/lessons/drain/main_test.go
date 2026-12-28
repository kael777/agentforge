package main

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/policy"
)

func TestPreview(t *testing.T) {
	for _, tc := range []struct {
		target  string
		age     time.Duration
		reason  string
		allowed bool
	}{
		{"api-01", 0, "below_min_ready", false},
		{"api-03", 0, "min_ready_met", true},
		{"api-99", 0, "target_not_in_service", false},
		{"api-03", 31 * time.Second, "target_unknown", false},
	} {
		got, err := preview(tc.target, tc.age, policy.DrainCapacity{})
		if err != nil || !got.Valid() || got.Reason != tc.reason || got.Allowed() != tc.allowed {
			t.Errorf("目标 %s，样本年龄 %v，得到 %+v, %v，期望 %s，放行 %t",
				tc.target, tc.age, got, err, tc.reason, tc.allowed)
		}
	}
}

func TestPreviewJSON(t *testing.T) {
	for _, tc := range []struct {
		mode policy.EvaluationMode
		want policy.RuleStatus
	}{
		{"", ""},
		{policy.ModeFast, policy.RuleSkipped},
		{policy.ModeFull, policy.RuleEvaluated},
	} {
		var output bytes.Buffer
		if err := runPreview(&output, "api-01", 0, true, tc.mode); err != nil {
			t.Fatal(err)
		}
		if tc.mode == "" {
			var result ops.PolicyResult
			if err := json.Unmarshal(output.Bytes(), &result); err != nil || result.Reason != "below_min_ready" ||
				bytes.Contains(output.Bytes(), []byte(`"results"`)) {
				t.Errorf("原有命令应保持简洁输出，得到 %s", output.String())
			}
			continue
		}
		var report policy.EvaluationReport
		if err := json.Unmarshal(output.Bytes(), &report); err != nil || report.Mode != tc.mode ||
			report.Final.Decision != ops.DecisionDeny || len(report.Results) != 2 || report.Results[1].Status != tc.want {
			t.Errorf("模式 %s 的 JSON 报告不符合预期，得到 %s", tc.mode, output.String())
		}
	}
}

func TestFailedPreviewKeepsReport(t *testing.T) {
	var output bytes.Buffer
	err := runPreview(&output, "bad/id", 0, true, policy.ModeFull)
	var report policy.EvaluationReport
	if err == nil || json.Unmarshal(output.Bytes(), &report) != nil || report.Final.Valid() ||
		len(report.Results) != 2 || report.Results[0].Status != policy.RuleFailed || report.Results[1].Status != policy.RuleEvaluated {
		t.Errorf("失败时也要输出诊断记录，得到 %s, %v", output.String(), err)
	}
}

func TestPreviewWithApproval(t *testing.T) {
	rules := policy.AllOf{policy.RequireApproval{}, policy.DrainCapacity{}}
	for _, tc := range []struct {
		target string
		want   ops.Decision
	}{
		{"api-03", ops.DecisionRequireApproval},
		{"api-01", ops.DecisionDeny},
	} {
		got, err := preview(tc.target, 0, rules)
		if err != nil || got.Decision != tc.want {
			t.Errorf("目标 %s，期望 %s，得到 %+v, %v", tc.target, tc.want, got, err)
		}
	}
}
