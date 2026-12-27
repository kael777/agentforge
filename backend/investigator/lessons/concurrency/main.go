// 在 backend/investigator 下运行 go run ./lessons/concurrency -limit 2。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

func main() {
	limit := flag.Int("limit", 2, "本批次最多同时检查多少个实例")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	start := time.Now()
	rows, summary, peak, err := runLocalBatch(ctx, *limit)
	fmt.Printf("本机实例 %d，并发上限 %d，服务端实测峰值 %d，耗时 %s\n",
		len(rows), *limit, peak, time.Since(start).Round(time.Millisecond))
	for _, row := range rows {
		fmt.Printf("%s  %-10s  %s\n", row.InstanceID, row.Result.State, row.Result.Reason)
	}
	if summary.Expected > 0 {
		fmt.Printf("已观测 %d/%d，就绪 %d，未就绪 %d，未知 %d，MinReady=%d，健康 %s\n",
			summary.Observed, summary.Expected, summary.Ready, summary.NotReady, summary.Unknown, summary.MinReady, summary.Health)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runLocalBatch(ctx context.Context, limit int) ([]ops.InstanceReadiness, ops.ReadinessSummary, int, error) {
	var counter requestCounter
	// 预期成员来自这份教学清单，即使检查失败也不缩小分母。
	ids := []string{"api-01", "api-02", "api-03", "api-04", "api-05", "api-06"}
	const minReady = 5
	tasks := make([]ops.ReadinessTask, len(ids))
	for i := range tasks {
		// 六个本地服务中只有 api-03 正在摘流。
		server := newLocalAPI(&counter, i == 2)
		defer server.Close()
		tasks[i] = ops.ReadinessTask{
			InstanceID: ids[i],
			Checker:    source.HTTPChecker{URL: server.URL + "/readyz", Timeout: 2 * time.Second},
		}
	}
	rows, err := ops.CheckReadinessBatch(ctx, tasks, limit, 30*time.Second)
	counter.mu.Lock()
	peak := counter.peak
	counter.mu.Unlock()
	if err != nil && rows == nil {
		return nil, ops.ReadinessSummary{}, peak, err
	}
	// 取消时仍展示已完成和未开始的实例，同时把批次错误交还给调用方。
	summary, summaryErr := ops.SummarizeReadiness(ids, rows, minReady)
	return rows, summary, peak, errors.Join(err, summaryErr)
}

// 这是服务端的测量器。互斥锁仅保护共享计数，等待 HTTP 响应时不持有锁。
type requestCounter struct {
	mu           sync.Mutex
	active, peak int
}

func newLocalAPI(counter *requestCounter, draining bool) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		counter.mu.Lock()
		counter.active++
		counter.peak = max(counter.peak, counter.active)
		counter.mu.Unlock()
		defer func() {
			counter.mu.Lock()
			counter.active--
			counter.mu.Unlock()
		}()

		// 人为增加响应延迟，便于比较不同上限。生产检查器无需等待这 150 毫秒。
		select {
		case <-r.Context().Done():
			return
		case <-time.After(150 * time.Millisecond):
		}
		w.Header().Set("Content-Type", "application/json")
		if draining {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"status":"shutting_down"}`)
			return
		}
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	}))
}
