package source_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

func TestFakeChecker(t *testing.T) {
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	ready := ops.ReadinessResult{State: ops.ReadinessReady, ObservedAt: &at}
	notReady := ops.ReadinessResult{State: ops.ReadinessNotReady, Reason: "queue_disconnected", ObservedAt: &at}
	tests := []struct {
		name       string
		checker    source.FakeChecker
		wantState  ops.ReadinessState
		wantReason string
		wantErr    error
	}{
		{"ready", source.FakeChecker{Result: ready}, ops.ReadinessReady, "", nil},
		{"not_ready", source.FakeChecker{Result: notReady}, ops.ReadinessNotReady, "queue_disconnected", nil},
		{"timeout", source.FakeChecker{Err: context.DeadlineExceeded}, ops.ReadinessUnknown, "probe_timeout", context.DeadlineExceeded},
		{"missing", source.FakeChecker{}, ops.ReadinessUnknown, "missing_observation", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// 把具体值传给只认识 ReadinessChecker 的函数。
			result, err := ops.CheckReadinessAt(t.Context(), tc.checker, at.Add(5*time.Second), 30*time.Second)
			t.Logf("state=%s reason=%q err=%v", result.State, result.Reason, err)
			if !errors.Is(err, tc.wantErr) || result.State != tc.wantState || result.Reason != tc.wantReason {
				t.Errorf("得到 %+v, %v，期望 %s, %q, %v", result, err, tc.wantState, tc.wantReason, tc.wantErr)
			}
		})
	}
}

func TestFakeCheckerNoObservation(t *testing.T) {
	var checker source.FakeChecker
	result, err := checker.Check(t.Context())
	if err != nil || result.State != ops.ReadinessUnknown || result.Reason != "missing_observation" || result.ObservedAt != nil {
		t.Fatalf("未设置样本时应明确报告缺测，得到 %+v, %v", result, err)
	}
}

func TestFakeCheckerCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	checker := source.FakeChecker{Err: context.DeadlineExceeded}
	result, err := checker.Check(ctx)
	if !errors.Is(err, context.Canceled) || result.State != ops.ReadinessUnknown {
		t.Fatalf("已取消的请求应优先于预设结果，得到 %+v, %v", result, err)
	}
}

func TestFakeCheckerFailure(t *testing.T) {
	checker := source.FakeChecker{Result: ops.ReadinessResult{State: ops.ReadinessReady}, Err: context.DeadlineExceeded}
	result, err := checker.Check(t.Context())
	if !errors.Is(err, context.DeadlineExceeded) || result.State != ops.ReadinessUnknown || result.Reason != "probe_timeout" {
		t.Fatalf("超时时不能交回预设的 Ready，得到 %+v, %v", result, err)
	}
}

func TestFakeCheckerRepeatable(t *testing.T) {
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	checker := source.FakeChecker{Result: ops.ReadinessResult{State: ops.ReadinessReady, ObservedAt: &at}}
	first, err := checker.Check(t.Context())
	if err != nil || first.ObservedAt == nil {
		t.Fatalf("缺少第一份样本，得到 %+v, %v", first, err)
	}
	// 改动返回值不能影响下一次读到的样本。
	original := at
	*first.ObservedAt = at.Add(time.Hour)
	second, err := checker.Check(t.Context())
	if err != nil || second.ObservedAt == nil || !second.ObservedAt.Equal(original) {
		t.Errorf("预设采样时间被改写，得到 %+v, %v", second, err)
	}
}
