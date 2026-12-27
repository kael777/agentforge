package ops

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"
)

func TestSummarizeReadinessInvalidInputs(t *testing.T) {
	for _, tc := range []struct {
		name     string
		ids      []string
		minReady int
		rows     []InstanceReadiness
	}{
		{"empty_service", nil, 1, nil},
		{"zero_threshold", []string{"api-01"}, 0, nil},
		{"impossible_threshold", []string{"api-01"}, 2, nil},
		{"duplicate_in_inventory", []string{"api-01", "api-01"}, 1, nil},
		{"invalid_id", []string{"bad/id"}, 1, nil},
		{"outside_inventory", []string{"api-01"}, 1, []InstanceReadiness{{InstanceID: "other-01"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := SummarizeReadiness(tc.ids, tc.rows, tc.minReady); err == nil {
				t.Errorf("期望拒绝输入，得到 %+v", got)
			}
		})
	}
}

func TestSummarizeReadinessUnusableSamples(t *testing.T) {
	at := time.Now()
	ids := []string{"api-01", "api-02", "api-03", "api-04", "api-05"}
	rows := []InstanceReadiness{
		{InstanceID: "api-01", Result: ReadinessResult{State: ReadinessReady, ObservedAt: &at}, Err: context.Canceled},
		{InstanceID: "api-02", Result: ReadinessResult{State: ReadinessReady}},
		{InstanceID: "api-03", Result: ReadinessResult{State: "unexpected", ObservedAt: &at}},
		{InstanceID: "api-04", Result: ReadinessResult{State: ReadinessNotReady, ObservedAt: &time.Time{}}},
		{InstanceID: "api-05", Result: ReadinessResult{State: ReadinessUnknown, Reason: "observation_expired", ObservedAt: &at}},
	}
	got, err := SummarizeReadiness(ids, rows, 2)
	if err != nil || got.Observed != 0 || got.Unknown != 5 || !slices.Equal(got.UnknownIDs, ids) {
		t.Fatalf("无效证据不能计为有效观测，得到 %+v, %v", got, err)
	}
}

func TestReadinessSummaryJSON(t *testing.T) {
	got, err := SummarizeReadiness([]string{"worker-01"}, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"expected", "observed", "ready", "not_ready", "unknown", "min_ready", "health", "unknown_ids"} {
		if _, ok := fields[name]; !ok {
			t.Errorf("JSON 缺少 %s，得到 %s", name, data)
		}
	}
}

func TestSummarizeReadiness(t *testing.T) {
	ids := []string{"api-01", "api-02", "api-03"}
	at := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	ready := ReadinessResult{State: ReadinessReady, ObservedAt: &at}
	notReady := ReadinessResult{State: ReadinessNotReady, Reason: "draining", ObservedAt: &at}
	timeout, errTimeout := ProbeFailure(context.DeadlineExceeded)
	one := InstanceReadiness{InstanceID: ids[0], Result: ready}
	two := InstanceReadiness{InstanceID: ids[1], Result: ready}
	three := InstanceReadiness{InstanceID: ids[2], Result: ready}
	down2 := InstanceReadiness{InstanceID: ids[1], Result: notReady}
	down3 := InstanceReadiness{InstanceID: ids[2], Result: notReady}
	lost3 := InstanceReadiness{InstanceID: ids[2], Result: timeout, Err: errTimeout}
	tests := []struct {
		name                    string
		rows                    []InstanceReadiness
		observed, ready         int
		notReadyIDs, unknownIDs []string
		health                  string
	}{
		{"all_ready", []InstanceReadiness{one, two, three}, 3, 3, nil, nil, "healthy"},
		{"at_min_ready", []InstanceReadiness{one, down2, three}, 3, 2, []string{"api-02"}, nil, "degraded"},
		{"below_min_ready", []InstanceReadiness{down3, one, down2}, 3, 1, []string{"api-02", "api-03"}, nil, "unhealthy"},
		{"missing_report", []InstanceReadiness{one, two}, 2, 2, nil, []string{"api-03"}, "unknown"},
		{"timeout", []InstanceReadiness{one, two, lost3}, 2, 2, nil, []string{"api-03"}, "unknown"},
		{"known_failure_and_gap", []InstanceReadiness{one, down2, lost3}, 2, 1, []string{"api-02"}, []string{"api-03"}, "unknown"},
		{"cannot_reach_min_even_if_unknown_ready", []InstanceReadiness{down3, down2}, 2, 0, []string{"api-02", "api-03"}, []string{"api-01"}, "unhealthy"},
		{"no_reports", nil, 0, 0, nil, ids, "unknown"},
		{"repeated_report", []InstanceReadiness{one, two, one}, 2, 2, nil, []string{"api-03"}, "unknown"},
		{"conflict_cannot_be_overwritten", []InstanceReadiness{one, two, down2, two, three}, 2, 2, nil, []string{"api-02"}, "unknown"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := SummarizeReadiness(ids, tc.rows, 2)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("已观测 %d/%d，就绪 %d，未就绪 %d，未知 %d，健康 %s", got.Observed, got.Expected, got.Ready, got.NotReady, got.Unknown, got.Health)
			if got.Expected != 3 || got.MinReady != 2 || got.Observed != tc.observed || got.Ready != tc.ready ||
				got.NotReady != len(tc.notReadyIDs) || got.Unknown != len(tc.unknownIDs) || string(got.Health) != tc.health ||
				!slices.Equal(got.NotReadyIDs, tc.notReadyIDs) || !slices.Equal(got.UnknownIDs, tc.unknownIDs) {
				t.Errorf("汇总不符合预期，得到 %+v，期望 %+v", got, tc)
			}
		})
	}
}
