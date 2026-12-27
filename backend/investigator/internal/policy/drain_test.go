package policy

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/inventory"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

// 每个用例拿到一份独立的清单和观测。前两个副本就绪，第三个明确未就绪。
func drainFixture() DrainInput {
	at := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	service := inventory.Service{
		ID: "api", Type: inventory.ServiceTypeAPI, Protocol: inventory.ProtocolHTTP, MinReady: 2,
		Readiness: &inventory.ReadinessProbe{
			HTTP:          &inventory.HTTPProbe{Endpoint: inventory.EndpointBusiness, Path: "/readyz"},
			MaxAgeSeconds: 30,
		},
	}
	for _, id := range []string{"api-01", "api-02", "api-03"} {
		service.Instances = append(service.Instances, inventory.Instance{
			ID: id, Host: "node-" + id,
			Endpoints: []inventory.Endpoint{{Name: inventory.EndpointBusiness, Protocol: inventory.ProtocolHTTP, Port: 8080}},
		})
	}
	ready := ops.ReadinessResult{State: ops.ReadinessReady, ObservedAt: &at}
	down := ops.ReadinessResult{State: ops.ReadinessNotReady, ObservedAt: &at}
	return DrainInput{
		Service: service, TargetID: "api-03", Now: at,
		Rows: []ops.InstanceReadiness{
			{InstanceID: "api-01", Result: ready},
			{InstanceID: "api-02", Result: ready},
			{InstanceID: "api-03", Result: down},
		},
	}
}

func TestEvaluateDrain(t *testing.T) {
	for _, tc := range []struct {
		target   string
		decision ops.Decision
		reason   string
		risks    []string
	}{
		{"api-01", ops.DecisionDeny, "below_min_ready", []string{"reduced_availability"}},
		{"api-03", ops.DecisionAllow, "min_ready_met", []string{"no_spare_capacity"}},
		{"api-99", ops.DecisionDeny, "target_not_in_service", nil},
	} {
		t.Run(tc.target, func(t *testing.T) {
			in := drainFixture()
			in.TargetID = tc.target
			got, err := EvaluateDrain(in)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("目标 %s，决策 %s，原因 %s，风险 %v", in.TargetID, got.Decision, got.Reason, got.Risks)
			if !got.Valid() || got.Decision != tc.decision || got.Reason != tc.reason || !slices.Equal(got.Risks, tc.risks) {
				t.Errorf("得到 %+v，期望 %s %s %v", got, tc.decision, tc.reason, tc.risks)
			}
		})
	}
}

func TestEvaluateDrainCapacity(t *testing.T) {
	t.Run("three_ready_leave_two", func(t *testing.T) {
		in := drainFixture()
		in.Rows[2].Result.State = ops.ReadinessReady
		got, err := EvaluateDrain(in)
		if err != nil || !got.Allowed() || !slices.Equal(got.Risks, []string{"no_spare_capacity"}) {
			t.Fatalf("3 个就绪，摘 1 个恰好满足下限，得到 %+v, %v", got, err)
		}
	})
	t.Run("above_min_ready", func(t *testing.T) {
		in := drainFixture()
		in.Service.MinReady = 1
		got, err := EvaluateDrain(in)
		if err != nil || !got.Allowed() || len(got.Risks) != 0 {
			t.Fatalf("仍有 2 个就绪且只需 1 个，应有余量，得到 %+v, %v", got, err)
		}
	})
	t.Run("not_ready_target_with_insufficient_peers", func(t *testing.T) {
		in := drainFixture()
		in.Rows[1].Result.State = ops.ReadinessNotReady
		// 同一个实例的第二条报告不能提供额外容量。
		in.Rows = append(in.Rows, in.Rows[0])
		got, err := EvaluateDrain(in)
		if err != nil || got.Decision != ops.DecisionDeny || got.Reason != "below_min_ready" {
			t.Fatalf("目标已未就绪，但只剩 1 个就绪，应拒绝，得到 %+v, %v", got, err)
		}
	})
}

func TestEvaluateDrainIncompleteEvidence(t *testing.T) {
	// 即使已确认的副本足够，也不能把缺测当作未就绪或就绪。
	for _, tc := range []struct {
		name   string
		change func(*DrainInput)
		reason string
	}{
		{"target_missing", func(in *DrainInput) {
			in.Rows = in.Rows[:2]
		}, "target_unknown"},
		{"target_timeout", func(in *DrainInput) {
			in.Rows[2].Err = context.DeadlineExceeded
		}, "target_unknown"},
		{"target_conflict", func(in *DrainInput) {
			row := in.Rows[2]
			row.Result.State = ops.ReadinessReady
			in.Rows = append(in.Rows, row)
		}, "target_unknown"},
		{"peer_missing", func(in *DrainInput) {
			in.Rows = in.Rows[1:]
		}, "incomplete_observations"},
		{"peer_unknown", func(in *DrainInput) {
			in.Rows[0].Result.State = ops.ReadinessUnknown
		}, "incomplete_observations"},
		{"peer_future", func(in *DrainInput) {
			future := in.Now.Add(time.Second)
			in.Rows[0].Result.ObservedAt = &future
		}, "incomplete_observations"},
		{"no_probe", func(in *DrainInput) {
			in.Service.Readiness = nil
		}, "probe_not_configured"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := drainFixture()
			in.Service.MinReady = 1
			tc.change(&in)
			got, err := EvaluateDrain(in)
			if err != nil || got.Decision != ops.DecisionDeny || got.Reason != tc.reason {
				t.Errorf("期望 deny %s，得到 %+v, %v", tc.reason, got, err)
			}
		})
	}
}

func TestEvaluateDrainRechecksAge(t *testing.T) {
	in := drainFixture()
	in.Now = in.Now.Add(30 * time.Second)
	atLimit, err := EvaluateDrain(in)
	if err != nil || !atLimit.Allowed() {
		t.Fatalf("恰好 30 秒仍可用，得到 %+v, %v", atLimit, err)
	}
	// 审批期间样本可能过期，包括原本明确未就绪的目标。
	in.Now = in.Now.Add(time.Nanosecond)
	expired, err := EvaluateDrain(in)
	if err != nil || expired.Decision != ops.DecisionDeny || expired.Reason != "target_unknown" {
		t.Errorf("样本已过期，应停止，得到 %+v, %v", expired, err)
	}
	if in.Rows[0].Result.State != ops.ReadinessReady || in.Rows[2].Result.State != ops.ReadinessNotReady {
		t.Error("评估不应改写原始观测")
	}
}

func TestEvaluateDrainInvalidInput(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*DrainInput)
	}{
		{"invalid_target", func(in *DrainInput) { in.TargetID = "other/api-03" }},
		{"zero_time", func(in *DrainInput) { in.Now = time.Time{} }},
		{"invalid_min_ready", func(in *DrainInput) { in.Service.MinReady = 0 }},
		{"invalid_probe", func(in *DrainInput) { in.Service.Readiness.MaxAgeSeconds = 0 }},
		{"duplicate_member", func(in *DrainInput) { in.Service.Instances[1].ID = "api-01" }},
		{"foreign_row", func(in *DrainInput) { in.Rows[0].InstanceID = "api-99" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := drainFixture()
			tc.change(&in)
			got, err := EvaluateDrain(in)
			if err == nil || got.Valid() || got.Allowed() {
				t.Errorf("非法输入应返回错误和无效结果，得到 %+v, %v", got, err)
			}
		})
	}
}
