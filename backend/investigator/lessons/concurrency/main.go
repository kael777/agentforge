// 在 backend/investigator 下运行 go run ./lessons/concurrency -limit 2。
package main

import (
	"context"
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
	rows, peak, err := runLocalBatch(ctx, *limit)
	fmt.Printf("本机实例 %d，并发上限 %d，服务端实测峰值 %d，耗时 %s\n",
		len(rows), *limit, peak, time.Since(start).Round(time.Millisecond))
	for _, row := range rows {
		fmt.Printf("%s  %-10s  %s\n", row.InstanceID, row.Result.State, row.Result.Reason)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runLocalBatch(ctx context.Context, limit int) ([]ops.InstanceReadiness, int, error) {
	var counter requestCounter
	tasks := make([]ops.ReadinessTask, 6)
	for i := range tasks {
		// 六个本地服务中只有 api-03 正在摘流。
		server := newLocalAPI(&counter, i == 2)
		defer server.Close()
		tasks[i] = ops.ReadinessTask{
			InstanceID: fmt.Sprintf("api-%02d", i+1),
			Checker:    source.HTTPChecker{URL: server.URL + "/readyz", Timeout: 2 * time.Second},
		}
	}
	rows, err := ops.CheckReadinessBatch(ctx, tasks, limit, 30*time.Second)
	counter.mu.Lock()
	peak := counter.peak
	counter.mu.Unlock()
	return rows, peak, err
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
