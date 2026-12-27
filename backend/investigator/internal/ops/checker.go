package ops

import (
	"context"
	"time"
)

// ReadinessChecker 检查一个已选定的实例。实现负责读取样本，调用方判断时效。
type ReadinessChecker interface {
	Check(ctx context.Context) (ReadinessResult, error)
}

// CheckReadiness 用于实时探测。传入时钟函数，等收到样本再读当前时间。
func CheckReadiness(ctx context.Context, checker ReadinessChecker, maxAge time.Duration) (ReadinessResult, error) {
	return checkReadiness(ctx, checker, time.Now, maxAge)
}

// CheckReadinessAt 用于回放，判断时刻由调用方指定。
func CheckReadinessAt(ctx context.Context, checker ReadinessChecker, now time.Time, maxAge time.Duration) (ReadinessResult, error) {
	return checkReadiness(ctx, checker, func() time.Time { return now }, maxAge)
}

func checkReadiness(ctx context.Context, checker ReadinessChecker, now func() time.Time, maxAge time.Duration) (ReadinessResult, error) {
	if err := ctx.Err(); err != nil {
		return ProbeFailure(err)
	}
	if checker == nil {
		return ReadinessResult{State: ReadinessUnknown, Reason: "probe_not_configured"}, nil
	}

	sample, err := checker.Check(ctx)
	if err != nil {
		return ProbeFailure(err)
	}
	return sample.AsOf(now(), maxAge), nil
}
