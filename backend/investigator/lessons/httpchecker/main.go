// 在 backend/investigator 目录运行 go run ./lessons/httpchecker。
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

func main() {
	// 一次只改变测试服务器的行为，客户端调用方式保持一致。
	run("正常", 2*time.Second, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	})
	run("正在摘流", 2*time.Second, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `{"status":"shutting_down"}`)
	})
	run("等待超时", 250*time.Millisecond, func(w http.ResponseWriter, r *http.Request) {
		// 客户端超时后会断开请求，服务端也可以停止工作。
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second): // 给教学示例留一个等待上限。
			w.WriteHeader(http.StatusGatewayTimeout)
		}
	})
}

func run(label string, timeout time.Duration, handler http.HandlerFunc) {
	// 1. 在回环地址上分配一个临时端口。
	server := httptest.NewServer(handler)
	defer server.Close()

	// 2. 给检查器绑定地址和请求超时。
	checker := source.HTTPChecker{URL: server.URL + "/readyz", Timeout: timeout}

	// 3. 通过上节课的接口检查。30 秒是观测有效期。
	result, err := ops.CheckReadiness(context.Background(), checker, 30*time.Second)
	if errors.Is(err, context.DeadlineExceeded) {
		// 只展示超时原因，省略底层错误中的临时地址。
		err = context.DeadlineExceeded
	}
	fmt.Printf("%s  state=%s  reason=%q  err=%v\n", label, result.State, result.Reason, err)
}
