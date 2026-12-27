package main

import (
	"context"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

func TestConcurrentCounters(t *testing.T) {
	at := time.Now()
	ready := ops.InstanceReadiness{Result: ops.ReadinessResult{State: ops.ReadinessReady, ObservedAt: &at}}
	rows := []ops.InstanceReadiness{
		{Result: ops.ReadinessResult{State: ops.ReadinessNotReady, ObservedAt: &at}},
		{Result: ops.ReadinessResult{State: ops.ReadinessUnknown}, Err: context.DeadlineExceeded},
	}
	for range 100 {
		rows = append(rows, ready)
	}
	locked, atomicCount := countConcurrent(rows)
	if locked != 100 || atomicCount != 100 {
		t.Fatalf("100 个并发加一，Mutex 得到 %d，Atomic 得到 %d", locked, atomicCount)
	}
}

func TestSplitUpdate(t *testing.T) {
	// 7 开始，两个协程读完旧值再分别写入，同一次更新被覆盖。
	if got := splitUpdate(); got != 8 {
		t.Fatalf("分开读写的实验应复现覆盖，得到 %d", got)
	}
}
