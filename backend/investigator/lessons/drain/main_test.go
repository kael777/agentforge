package main

import (
	"testing"
	"time"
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
		got, err := preview(tc.target, tc.age)
		if err != nil || !got.Valid() || got.Reason != tc.reason || got.Allowed() != tc.allowed {
			t.Errorf("目标 %s，样本年龄 %v，得到 %+v, %v，期望 %s，放行 %t",
				tc.target, tc.age, got, err, tc.reason, tc.allowed)
		}
	}
}
