package policy

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

func TestEvaluationReportModes(t *testing.T) {
	in := drainFixture()
	in.TargetID = "api-01"
	rules := AllOf{DrainCapacity{}, RequireApproval{}}
	for _, tc := range []struct {
		mode     EvaluationMode
		status   RuleStatus
		decision ops.Decision
	}{
		{ModeFast, RuleSkipped, ""},
		{ModeFull, RuleEvaluated, ops.DecisionRequireApproval},
	} {
		t.Run(string(tc.mode), func(t *testing.T) {
			report, err := rules.EvaluateReport(in, tc.mode)
			if err != nil || len(report.Results) != 2 {
				t.Fatalf("期望两条记录，得到 %+v, %v", report, err)
			}
			if report.Mode != tc.mode || report.TargetID != "api-01" || report.ServiceID != "api" ||
				!report.EvaluatedAt.Equal(in.Now) || report.Final.Decision != ops.DecisionDeny || report.Final.Reason != "below_min_ready" {
				t.Errorf("请求信息或最终结论不正确，得到 %+v", report)
			}
			first, second := report.Results[0], report.Results[1]
			if first.Name != "drain_capacity" || first.Status != RuleEvaluated || first.Result.Decision != ops.DecisionDeny ||
				second.Name != "require_approval" || second.Status != tc.status || second.Result.Decision != tc.decision {
				t.Fatalf("期望容量拒绝，审批规则状态为 %s，得到 %+v", tc.status, report.Results)
			}
			t.Logf("容量 %s/%s，审批 %s，最终 %s", first.Status, first.Result.Decision, second.Status, report.Final.Decision)
			if tc.status == RuleSkipped {
				data, err := json.Marshal(second)
				var row map[string]json.RawMessage
				if err != nil || json.Unmarshal(data, &row) != nil || row["result"] != nil || second.Duration != nil {
					t.Errorf("跳过的规则不能产生结论或耗时，得到 %s, %v", data, err)
				}
			}
		})
	}
}

func TestRuleDurationZero(t *testing.T) {
	// 虚拟时钟下两条规则都不等待，运行耗时恰好为零。
	synctest.Test(t, func(t *testing.T) {
		in := drainFixture()
		in.TargetID = "api-01"
		report, err := (AllOf{DrainCapacity{}, RequireApproval{}}).EvaluateReport(in, ModeFast)
		if err != nil {
			t.Fatal(err)
		}
		first, err := json.Marshal(report.Results[0])
		if err != nil || !bytes.Contains(first, []byte(`"duration_ns":0`)) {
			t.Fatalf("已运行且耗时为零也应记录，得到 %s, %v", first, err)
		}
		second, err := json.Marshal(report.Results[1])
		if err != nil || bytes.Contains(second, []byte(`"duration_ns"`)) {
			t.Fatalf("未运行不应写耗时，得到 %s, %v", second, err)
		}
	})
}

type countedRule struct {
	name string
	fixedPolicy
	calls int
}

func (r *countedRule) Name() string { return r.name }

func (r *countedRule) Evaluate(in DrainInput) (ops.PolicyResult, error) {
	r.calls++
	time.Sleep(time.Millisecond)
	return r.fixedPolicy.Evaluate(in)
}

func TestEvaluationReportNested(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		in := drainFixture()
		in.TargetID = "api-01"
		gateway := &countedRule{name: "gateway", fixedPolicy: fixedPolicy{result: ops.PolicyResult{
			Decision: ops.DecisionDeny, Reason: "gateway_unknown", Risks: []string{"traffic_uncertain"},
		}}}
		group := AllOf{DrainCapacity{}, gateway}
		rules := AllOf{RequireApproval{}, &group, AllOf{RequireApproval{}}}

		fast, err := rules.EvaluateReport(in, ModeFast)
		if err != nil || gateway.calls != 0 || len(fast.Results) != 3 || len(fast.Results[1].Children) != 2 ||
			fast.Results[1].Children[1].Status != RuleSkipped || fast.Results[2].Status != RuleSkipped ||
			len(fast.Results[2].Children) != 1 || fast.Results[2].Children[0].Status != RuleSkipped {
			t.Fatalf("快速模式应标记整棵树上未运行的规则，得到 %+v, %v", fast, err)
		}
		full, err := rules.EvaluateReport(in, ModeFull)
		if err != nil || gateway.calls != 1 || len(full.Results) != 3 || len(full.Results[1].Children) != 2 {
			t.Fatalf("完整模式应运行每条子规则一次，得到 %+v, %v", full, err)
		}
		last := full.Results[1].Children[1]
		if last.Duration == nil || *last.Duration != time.Millisecond || last.Result.Reason != "gateway_unknown" ||
			full.Final.Reason != "below_min_ready" || !slices.Equal(full.Final.Risks, []string{"reduced_availability", "traffic_uncertain"}) {
			t.Errorf("应保留首个拒绝原因、所有风险和各规则的耗时，得到 %+v", full)
		}
		gateway.result.Risks[0] = "changed"
		if !slices.Equal(last.Result.Risks, []string{"traffic_uncertain"}) {
			t.Error("规则复用自己的风险切片后不应改写历史记录")
		}
	})
}

func TestEvaluationReportFailures(t *testing.T) {
	cause := errors.New("private probe address")
	broken := fixedPolicy{err: cause}
	rules := AllOf{DrainCapacity{}, broken, RequireApproval{}, fixedPolicy{}}
	for _, mode := range []EvaluationMode{ModeFast, ModeFull} {
		t.Run(string(mode), func(t *testing.T) {
			report, err := rules.EvaluateReport(drainFixture(), mode)
			if !errors.Is(err, cause) || report.Final.Valid() || len(report.Results) != 4 {
				t.Fatalf("评估失败时要保留四条记录并清空结论，得到 %+v, %v", report, err)
			}
			rows := report.Results
			if !rows[0].Result.Allowed() || rows[1].Status != RuleFailed || rows[1].ErrorCode != "evaluation_failed" {
				t.Errorf("失败前的放行和失败原因都应保留，得到 %+v", rows)
			}
			if mode == ModeFast && (rows[2].Status != RuleSkipped || rows[3].Status != RuleSkipped) {
				t.Errorf("快速模式出错后须停止，得到 %+v", rows)
			}
			if mode == ModeFull && (rows[2].Status != RuleEvaluated || rows[3].ErrorCode != "invalid_result") {
				t.Errorf("完整模式还要检查后续规则，得到 %+v", rows)
			}
			data, err := json.Marshal(report)
			if err != nil || bytes.Contains(data, []byte(cause.Error())) || bytes.Contains(data, []byte(`"final"`)) {
				t.Errorf("不能输出原始错误或无效结论，得到 %s, %v", data, err)
			}
		})
	}
}

func TestEvaluationReportInvalidModeOrName(t *testing.T) {
	rule := &countedRule{name: " ", fixedPolicy: fixedPolicy{result: ops.PolicyResult{Decision: ops.DecisionAllow, Reason: "test"}}}
	report, err := (AllOf{rule}).EvaluateReport(drainFixture(), ModeFull)
	if err == nil || rule.calls != 0 || len(report.Results) != 1 || report.Results[0].ErrorCode != "invalid_policy" {
		t.Fatalf("空白名称应在评估之前报错，得到 %+v, %v", report, err)
	}
	rule.name = "test"
	report, err = (AllOf{rule}).EvaluateReport(drainFixture(), "other")
	if err == nil || rule.calls != 0 || report.Final.Valid() {
		t.Fatalf("未知模式不能运行规则，得到 %+v, %v", report, err)
	}
}

func TestEvaluationReportSkippedNil(t *testing.T) {
	in := drainFixture()
	in.TargetID = "api-01"
	rules := AllOf{DrainCapacity{}, nil}
	report, err := rules.EvaluateReport(in, ModeFast)
	if err != nil || report.Final.Decision != ops.DecisionDeny || len(report.Results) != 2 || report.Results[1].Status != RuleSkipped {
		t.Fatalf("拒绝后应保留未评估的位置，得到 %+v, %v", report, err)
	}
	report, err = rules.EvaluateReport(in, ModeFull)
	if err == nil || report.Final.Valid() || len(report.Results) != 2 ||
		report.Results[0].Result.Decision != ops.DecisionDeny || report.Results[1].Status != RuleFailed {
		t.Fatalf("完整模式应同时记录业务拒绝和缺失规则，不能伪造最终结论，得到 %+v, %v", report, err)
	}
}
