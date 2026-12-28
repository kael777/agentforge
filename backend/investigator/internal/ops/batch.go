package ops

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// ReadinessTask 绑定同一服务内的实例 ID 和已经选定的检查器。
type ReadinessTask struct {
	InstanceID string
	Checker    ReadinessChecker
}

// InstanceReadiness 只向外展示结构化结果，底层错误留给 Go 调用方。
type InstanceReadiness struct {
	InstanceID string          `json:"instance_id"`
	Result     ReadinessResult `json:"result"`
	Err        error           `json:"-"`
}

// CheckReadinessBatch 按输入顺序返回同一服务的检查结果。单项错误保存在对应行。
// limit 限制本批次同时执行的检查数。取消会保留已完成的结果，并返回 ctx.Err()。
func CheckReadinessBatch(ctx context.Context, tasks []ReadinessTask, limit int, maxAge time.Duration) ([]InstanceReadiness, error) {
	return checkReadinessBatch(ctx, tasks, limit, maxAge, time.Now)
}

// CheckReadinessBatchAt 供离线样本使用。单项检查和最后一次时效校验共享同一时刻。
func CheckReadinessBatchAt(ctx context.Context, tasks []ReadinessTask, limit int, maxAge time.Duration, at time.Time) ([]InstanceReadiness, error) {
	return checkReadinessBatch(ctx, tasks, limit, maxAge, func() time.Time { return at })
}

func checkReadinessBatch(ctx context.Context, tasks []ReadinessTask, limit int, maxAge time.Duration, clock func() time.Time) ([]InstanceReadiness, error) {
	if err := validateBatch(tasks, limit, maxAge); err != nil {
		return nil, err
	}
	rows := make([]InstanceReadiness, len(tasks))
	for i, task := range tasks {
		rows[i].InstanceID = task.InstanceID
	}

	// 每个协程一次只执行一个 Check。空闲的协程才能接收下一个下标。
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range min(limit, len(tasks)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				// 取消和派发可能同时发生，取到任务后再确认一次。
				if ctx.Err() != nil {
					return
				}
				// 每个下标只发送一次，协程各自写对应的行，无需并发 append。
				rows[i].Result, rows[i].Err = checkReadiness(ctx, tasks[i].Checker, clock, maxAge)
			}
		}()
	}

	dispatchChecks(ctx, jobs, len(tasks))
	wg.Wait()

	// 此时所有写入都已结束。用同一时刻重新判断最先返回的样本是否已过期。
	batchErr := ctx.Err()
	now := clock()
	for i := range rows {
		if batchErr != nil && rows[i].Result.State == "" {
			rows[i].Result = ReadinessResult{State: ReadinessUnknown, Reason: "not_started"}
			rows[i].Err = batchErr
			continue
		}
		rows[i].Result = rows[i].Result.AsOf(now, maxAge)
	}
	return rows, batchErr
}

// 唯一发送方负责关闭通道，让等待任务的协程退出 for range。
func dispatchChecks(ctx context.Context, jobs chan<- int, count int) {
	defer close(jobs)
	for i := range count {
		select {
		case jobs <- i:
		case <-ctx.Done():
			return
		}
	}
}

func validateBatch(tasks []ReadinessTask, limit int, maxAge time.Duration) error {
	if limit <= 0 {
		return errors.New("concurrency limit must be positive")
	}
	if maxAge <= 0 {
		return errors.New("max age must be positive")
	}
	seen := make(map[string]bool, len(tasks))
	for _, task := range tasks {
		if !ValidResourceName(task.InstanceID) {
			return fmt.Errorf("invalid instance id %q", task.InstanceID)
		}
		if seen[task.InstanceID] {
			return fmt.Errorf("duplicate instance id %q", task.InstanceID)
		}
		seen[task.InstanceID] = true
	}
	return nil
}
