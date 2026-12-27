package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"testing"
	"time"
)

func TestReadinessStateValid(t *testing.T) {
	tests := []struct {
		state ReadinessState
		want  bool
	}{
		{"ready", true},
		{"not_ready", true},
		{"unknown", true},
		{"", false},
		{"healthy", false},
		{"READY", false},
	}

	for _, tc := range tests {
		if got := tc.state.Valid(); got != tc.want {
			t.Errorf("ReadinessState(%q).Valid() = %t, want %t", tc.state, got, tc.want)
		}
	}
}

func TestReadinessProbeFailure(t *testing.T) {
	tests := []struct {
		name   string
		cause  error
		reason string
	}{
		{"timeout", fmt.Errorf("GET http://node-b:19091: %w", context.DeadlineExceeded), "probe_timeout"},
		{"canceled", fmt.Errorf("read canceled: %w", context.Canceled), "probe_canceled"},
		{"other", errors.New("cannot read metrics from node-b"), "probe_failed"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result, err := ProbeFailure(tc.cause)
			t.Logf("实例状态 %s，原因 %s，调用方收到错误 %t", result.State, result.Reason, err != nil)
			if !errors.Is(err, tc.cause) {
				t.Fatalf("调用方需要原始错误，得到 %v", err)
			}
			if result.State != ReadinessUnknown || result.Reason != tc.reason || result.ObservedAt != nil {
				t.Fatalf("检查失败时应返回 unknown、原因码且不伪造观测时间，得到 %+v", result)
			}
		})
	}
}

func TestReadinessResultAsOf(t *testing.T) {
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	ready := ReadinessResult{State: ReadinessReady, ObservedAt: &at}
	notReady := ReadinessResult{State: ReadinessNotReady, Reason: "queue_disconnected", ObservedAt: &at}
	timeout, _ := ProbeFailure(context.DeadlineExceeded)
	expired := ReadinessResult{State: ReadinessUnknown, Reason: "observation_expired", ObservedAt: &at}
	missing := ReadinessResult{State: ReadinessUnknown, Reason: "missing_observation"}
	const maxAge = 30 * time.Second

	tests := []struct {
		name   string
		sample ReadinessResult
		age    time.Duration
		want   ReadinessResult
	}{
		{"ready_at_limit", ready, maxAge, ready},
		{"ready_just_expired", ready, maxAge + time.Nanosecond, expired},
		{"not_ready", notReady, time.Second, notReady},
		{"not_ready_also_expires", notReady, time.Minute, expired},
		{"preserve_timeout_reason", timeout, time.Minute, timeout},
		{"no_sample", ReadinessResult{}, 0, missing},
		{"missing_time", ReadinessResult{State: ReadinessReady}, 0, missing},
		{"zero_time", ReadinessResult{State: ReadinessReady, ObservedAt: &time.Time{}}, 0, missing},
		{
			name: "future_time", sample: ready, age: -time.Second,
			want: ReadinessResult{State: ReadinessUnknown, Reason: "future_observation", ObservedAt: &at},
		},
		{
			name: "invalid_state", sample: ReadinessResult{State: "healthy", ObservedAt: &at},
			want: ReadinessResult{State: ReadinessUnknown, Reason: "invalid_state", ObservedAt: &at},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			now := at.Add(tc.age)
			got := tc.sample.AsOf(now, maxAge)
			t.Logf("在 %s 判断，状态 %s，原因 %q", now.Format(time.RFC3339Nano), got.State, got.Reason)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("AsOf(%v, %v) = %+v, want %+v", now, maxAge, got, tc.want)
			}
		})
	}
}

func TestReadinessResultInvalidMaxAge(t *testing.T) {
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	sample := ReadinessResult{State: ReadinessReady, ObservedAt: &at}
	for _, maxAge := range []time.Duration{0, -time.Second} {
		got := sample.AsOf(at, maxAge)
		if got.State != ReadinessUnknown || got.Reason != "invalid_max_age" {
			t.Errorf("无效的有效期 %v 不应产生确定结论，得到 %+v", maxAge, got)
		}
	}
}

func TestReadinessResultJSON(t *testing.T) {
	at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	timeout, _ := ProbeFailure(fmt.Errorf("GET http://node-b:19091: %w", context.DeadlineExceeded))
	tests := []struct {
		name   string
		result ReadinessResult
		want   map[string]string
	}{
		{
			name:   "with_observation",
			result: ReadinessResult{State: ReadinessReady, ObservedAt: &at},
			want:   map[string]string{"state": "ready", "observed_at": "2026-12-26T10:00:00Z"},
		},
		{
			name:   "timeout_without_internal_address_or_timestamp",
			result: timeout,
			want:   map[string]string{"state": "unknown", "reason": "probe_timeout"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			data, err := json.Marshal(tc.result)
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]string
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			if !maps.Equal(got, tc.want) {
				t.Errorf("JSON = %s, want %v", data, tc.want)
			}
		})
	}
}
