package ops

import (
	"context"
	"errors"
	"testing"
	"time"
)

// 记录调用，验证调用方有没有把本次请求交给注入的检查器。
type recordingChecker struct {
	calls  int
	ctx    context.Context
	sample ReadinessResult
	err    error
}

func (c *recordingChecker) Check(ctx context.Context) (ReadinessResult, error) {
	c.calls++
	c.ctx = ctx
	return c.sample, c.err
}

func TestCheckReadinessLive(t *testing.T) {
	old := time.Now().Add(-time.Minute)
	checker := &recordingChecker{sample: ReadinessResult{State: ReadinessReady, ObservedAt: &old}}
	got, err := CheckReadiness(t.Context(), checker, 30*time.Second)
	if err != nil || got.State != ReadinessUnknown || got.Reason != "observation_expired" {
		t.Fatalf("实时查询也必须检查样本是否到期，得到 %+v, %v", got, err)
	}
}

func TestCheckReadinessAt(t *testing.T) {
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	sample := ReadinessResult{State: ReadinessReady, ObservedAt: &at}
	tests := []struct {
		name       string
		age        time.Duration
		wantState  ReadinessState
		wantReason string
	}{
		{"fresh", 5 * time.Second, ReadinessReady, ""},
		{"expired", 31 * time.Second, ReadinessUnknown, "observation_expired"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			checker := &recordingChecker{sample: sample}
			got, err := CheckReadinessAt(ctx, checker, at.Add(tc.age), 30*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			if checker.calls != 1 || checker.ctx != ctx {
				t.Fatalf("应使用传入的 ctx 检查一次，实际调用 %d 次，ctx 一致 %t", checker.calls, checker.ctx == ctx)
			}
			if got.State != tc.wantState || got.Reason != tc.wantReason || got.ObservedAt == nil || !got.ObservedAt.Equal(at) {
				t.Errorf("样本年龄 %v，得到 %+v，期望 %s %q 并保留采样时间", tc.age, got, tc.wantState, tc.wantReason)
			}
		})
	}
}

func TestCheckReadinessAtNoChecker(t *testing.T) {
	// 清单允许省略 readiness。这时没有检查器可注入。
	got, err := CheckReadinessAt(t.Context(), nil, time.Now(), time.Minute)
	if err != nil || got.State != ReadinessUnknown || got.Reason != "probe_not_configured" || got.ObservedAt != nil {
		t.Fatalf("未配置探针时应保留未知状态，得到 %+v, %v", got, err)
	}
}

func TestCheckReadinessAtCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	checker := &recordingChecker{}
	got, err := CheckReadinessAt(ctx, checker, time.Now(), time.Minute)
	if checker.calls != 0 || !errors.Is(err, context.Canceled) || got.State != ReadinessUnknown {
		t.Fatalf("调用已取消，应跳过检查，得到 calls=%d, result=%+v, err=%v", checker.calls, got, err)
	}
}

func TestCheckReadinessAtFailure(t *testing.T) {
	// 即使底层同时交回旧的 Ready 样本，失败的读取也不能证明就绪。
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	checker := &recordingChecker{
		sample: ReadinessResult{State: ReadinessReady, ObservedAt: &at},
		err:    context.DeadlineExceeded,
	}
	got, err := CheckReadinessAt(t.Context(), checker, at, time.Minute)
	if !errors.Is(err, context.DeadlineExceeded) || got.State != ReadinessUnknown || got.Reason != "probe_timeout" {
		t.Fatalf("检查失败应返回 unknown 和原始错误，得到 %+v, %v", got, err)
	}
}
