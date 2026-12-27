package main

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

func TestLocalBatch(t *testing.T) {
	rows, summary, peak, err := runLocalBatch(t.Context(), 2)
	if err != nil || len(rows) != 6 || peak < 1 || peak > 2 {
		t.Fatalf("期望六个实例且最多两份检查同时运行，得到 %d 个，峰值 %d，错误 %v", len(rows), peak, err)
	}
	if summary.Expected != 6 || summary.Observed != 6 || summary.Ready != 5 ||
		summary.NotReady != 1 || len(summary.NotReadyIDs) != 1 || summary.NotReadyIDs[0] != "api-03" || summary.Health != ops.HealthDegraded {
		t.Errorf("六个本地 HTTP 实例应定位到摘流的 api-03，得到 %+v", summary)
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

func TestCanceledBatchStillReportsCoverage(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, summary, peak, err := runLocalBatch(ctx, 2)
	if !errors.Is(err, context.Canceled) || summary.Expected != 6 || summary.Unknown != 6 ||
		summary.Observed != 0 || summary.Health != ops.HealthUnknown || peak != 0 {
		t.Errorf("预先取消时保留六个成员且不发请求，得到 %+v，峰值 %d，错误 %v", summary, peak, err)
	}
}
