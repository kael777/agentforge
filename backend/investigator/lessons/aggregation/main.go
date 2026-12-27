// 在 backend/investigator 下运行 go run ./lessons/aggregation。
package main

import (
	"context"
	"fmt"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

func main() {
	fmt.Printf("从 7 开始加两次，分开的 Load 和 Store 得到 %d，正确值为 9\n", splitUpdate())

	// 同一个服务，前两个实例始终就绪。只改变第三个实例的检查结果。
	ids := []string{"api-01", "api-02", "api-03"}
	const minReady = 2
	at := time.Now()
	ready := source.FakeChecker{Result: ops.ReadinessResult{State: ops.ReadinessReady, ObservedAt: &at}}
	draining := source.FakeChecker{Result: ops.ReadinessResult{State: ops.ReadinessNotReady, Reason: "draining", ObservedAt: &at}}
	timeout := source.FakeChecker{Err: context.DeadlineExceeded}
	for _, scenario := range []struct {
		name  string
		third ops.ReadinessChecker
	}{
		{"全部就绪", ready},
		{"正在摘流", draining},
		{"检查超时", timeout},
	} {
		tasks := []ops.ReadinessTask{
			{InstanceID: ids[0], Checker: ready},
			{InstanceID: ids[1], Checker: ready},
			{InstanceID: ids[2], Checker: scenario.third},
		}
		rows, err := ops.CheckReadinessBatch(context.Background(), tasks, 2, 30*time.Second)
		if err != nil {
			panic(err)
		}
		// 课堂对照实验使用相同的结果。实际汇总只需要下一行的 SummarizeReadiness。
		locked, atomicCount := countConcurrent(rows)
		summary, err := ops.SummarizeReadiness(ids, rows, minReady)
		if err != nil {
			panic(err)
		}
		fmt.Printf("%s  Mutex=%d Atomic=%d 汇总=%d  观测=%d/%d 未就绪=%v 未知=%v 健康=%s\n",
			scenario.name, locked, atomicCount, summary.Ready, summary.Observed, summary.Expected,
			summary.NotReadyIDs, summary.UnknownIDs, summary.Health)
	}
}
