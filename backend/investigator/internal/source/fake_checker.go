// Package source 提供运维查询使用的数据源。
package source

import (
	"context"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

// FakeChecker 使用预设样本或错误，供离线练习和测试使用。
type FakeChecker struct {
	Result ops.ReadinessResult
	Err    error
}

// 编译时确认 FakeChecker 的方法签名满足接口。
var _ ops.ReadinessChecker = FakeChecker{}

// Check 每次返回同一个预设场景。取消优先于模拟错误，错误优先于样本。
func (f FakeChecker) Check(ctx context.Context) (ops.ReadinessResult, error) {
	if err := ctx.Err(); err != nil {
		return ops.ProbeFailure(err)
	}
	if f.Err != nil {
		return ops.ProbeFailure(f.Err)
	}
	if f.Result == (ops.ReadinessResult{}) {
		return ops.ReadinessResult{State: ops.ReadinessUnknown, Reason: "missing_observation"}, nil
	}

	// 值接收者复制了结构体，但 ObservedAt 仍指向原时间。复制时间以隔离每次返回的样本。
	result := f.Result
	if result.ObservedAt != nil {
		at := *result.ObservedAt
		result.ObservedAt = &at
	}
	return result, nil
}
