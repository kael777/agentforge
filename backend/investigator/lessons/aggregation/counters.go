package main

import (
	"sync"
	"sync/atomic"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

// 仅供演示。输入是同一批次已经校验过的结果，每个实例只有一行。
func countConcurrent(rows []ops.InstanceReadiness) (int, int64) {
	var wg sync.WaitGroup
	var mu sync.Mutex
	var locked int
	var atomicCount atomic.Int64

	for _, row := range rows {
		if row.Err != nil || row.Result.State != ops.ReadinessReady {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()

			// 方法一，整段读、改、写都放在同一把锁内。
			mu.Lock()
			locked++
			mu.Unlock()

			// 方法二，单个计数器用一次原子操作完成加一。
			atomicCount.Add(1)
		}()
	}
	wg.Wait()
	return locked, atomicCount.Load()
}

// 反例。每次 Load 和 Store 都是原子的，但组合起来会丢更新。
// 用一个屏障让两个协程都读到 7，稳定复现错误，不引入数据竞争。
func splitUpdate() int64 {
	var n atomic.Int64
	n.Store(7)
	var read, finished sync.WaitGroup
	read.Add(2)
	finished.Add(2)
	for range 2 {
		go func() {
			defer finished.Done()
			old := n.Load()
			read.Done()
			read.Wait()
			n.Store(old + 1)
		}()
	}
	finished.Wait()
	return n.Load()
}
