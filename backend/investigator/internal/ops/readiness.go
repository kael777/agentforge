package ops

import (
	"context"
	"errors"
	"time"
)

// ReadinessState 描述对实例就绪情况的判断。
type ReadinessState string

const (
	ReadinessReady    ReadinessState = "ready"
	ReadinessNotReady ReadinessState = "not_ready"
	ReadinessUnknown  ReadinessState = "unknown"
)

// Valid 只检查状态值是否合法。unknown 是合法状态，空字符串不是。
func (s ReadinessState) Valid() bool {
	return s == ReadinessReady || s == ReadinessNotReady || s == ReadinessUnknown
}

// ReadinessResult 保存一次就绪判断。ObservedAt 只记录真实样本的采集时间。
type ReadinessResult struct {
	State      ReadinessState `json:"state"`
	Reason     string         `json:"reason,omitempty"` // 稳定的原因码，避免在结果中暴露底层错误。
	ObservedAt *time.Time     `json:"observed_at,omitempty"`
}

// ProbeFailure 供检查器在 err != nil 时调用。调用方保留原始错误，结果只包含可展示的原因码。
func ProbeFailure(err error) (ReadinessResult, error) {
	reason := "probe_failed"
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		reason = "probe_timeout"
	case errors.Is(err, context.Canceled):
		reason = "probe_canceled"
	}
	return ReadinessResult{State: ReadinessUnknown, Reason: reason}, err
}

// AsOf 根据指定时刻和有效期判断样本是否仍可用，保留原始样本供回放。
// 恰好达到有效期时仍有效。未就绪的证据也会过期。
func (r ReadinessResult) AsOf(now time.Time, maxAge time.Duration) ReadinessResult {
	switch {
	case r.State == ReadinessUnknown:
		return r // 例如探针超时，保留更具体的失败原因。
	case r.ObservedAt == nil || r.ObservedAt.IsZero():
		return ReadinessResult{State: ReadinessUnknown, Reason: "missing_observation"}
	case !r.State.Valid():
		r.Reason = "invalid_state"
	case maxAge <= 0:
		r.Reason = "invalid_max_age"
	case r.ObservedAt.After(now):
		r.Reason = "future_observation"
	case now.Sub(*r.ObservedAt) > maxAge:
		r.Reason = "observation_expired"
	default:
		return r
	}
	r.State = ReadinessUnknown
	return r
}
