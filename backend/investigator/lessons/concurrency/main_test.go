package main

import (
	"fmt"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

func TestLocalBatch(t *testing.T) {
	rows, peak, err := runLocalBatch(t.Context(), 2)
	if err != nil || len(rows) != 6 || peak < 1 || peak > 2 {
		t.Fatalf("期望六个实例且最多两份检查同时运行，得到 %d 个，峰值 %d，错误 %v", len(rows), peak, err)
	}
	for i, row := range rows {
		want := ops.ReadinessReady
		if i == 2 {
			want = ops.ReadinessNotReady
		}
		if row.InstanceID != fmt.Sprintf("api-%02d", i+1) || row.Result.State != want || row.Err != nil {
			t.Errorf("第 %d 行应为 %s，得到 %+v", i+1, want, row)
		}
	}
}
