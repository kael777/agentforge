package source_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

func TestHTTPCheckerLiveSample(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	}))
	defer server.Close()

	checker := source.HTTPChecker{URL: server.URL + "/readyz", Timeout: 2 * time.Second}
	got, err := ops.CheckReadiness(t.Context(), checker, 30*time.Second)
	if err != nil || got.State != ops.ReadinessReady || got.ObservedAt == nil {
		t.Fatalf("应在响应到达后判断时效，得到 %+v, %v", got, err)
	}
}

func TestHTTPCheckerReadyz(t *testing.T) {
	tests := []struct {
		name       string
		code       int
		body       string
		want       ops.ReadinessState
		wantReason string
	}{
		{"api_ready", 200, `{"status":"ok","checks":{"database":"ok"}}`, ops.ReadinessReady, ""},
		{"ws_ready", 200, `{"status":"ok"}`, ops.ReadinessReady, ""},
		{"database_error", 503, `{"status":"error","checks":{"database":"error"}}`, ops.ReadinessNotReady, "service_unavailable"},
		{"ws_draining", 503, `{"status":"shutting_down"}`, ops.ReadinessNotReady, "shutting_down"},
		{"wrong_path", 404, `{"status":"error"}`, ops.ReadinessUnknown, "probe_failed"},
		{"proxy_error", 503, "gateway offline", ops.ReadinessUnknown, "probe_failed"},
		{"html_instead_of_json", 200, "<html>Login</html>", ops.ReadinessUnknown, "probe_failed"},
		{"conflicting_status", 200, `{"status":"error"}`, ops.ReadinessUnknown, "probe_failed"},
		{"unknown_status", 503, `{"status":"ok"}`, ops.ReadinessUnknown, "probe_failed"},
		{"too_large", 200, `{"status":"ok"}` + strings.Repeat(" ", 8192), ops.ReadinessUnknown, "probe_failed"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// 真正的 HTTP 往返。服务只在本机随机端口监听。
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method != "GET" || r.URL.RequestURI() != "/readyz" {
					t.Errorf("收到意外请求 %s %s", r.Method, r.URL.RequestURI())
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.code)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()

			checker := source.HTTPChecker{URL: server.URL + "/readyz", Timeout: 2 * time.Second}
			start := time.Now()
			got, err := checker.Check(t.Context())
			if requests.Load() != 1 {
				t.Fatalf("期望发起一次请求，实际 %d 次", requests.Load())
			}
			t.Logf("HTTP %d → %s，原因 %q，检查出错 %t", tc.code, got.State, got.Reason, err != nil)
			if got.State != tc.want || got.Reason != tc.wantReason {
				t.Errorf("得到 %+v, %v，期望 %s %q", got, err, tc.want, tc.wantReason)
			}
			if tc.want == ops.ReadinessUnknown {
				if err == nil || got.ObservedAt != nil {
					t.Errorf("无效响应应有错误且无观测时间，得到 %+v, %v", got, err)
				}
			} else if err != nil || got.ObservedAt == nil || got.ObservedAt.Before(start) || got.ObservedAt.After(time.Now()) {
				t.Errorf("有效响应应保留实际观测时间，得到 %+v, %v", got, err)
			}
		})
	}
}

func TestHTTPCheckerDoesNotFollowRedirect(t *testing.T) {
	var redirected atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/readyz" {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		redirected.Store(true)
		_, _ = io.WriteString(w, `{"status":"ok"}`)
	}))
	defer server.Close()
	checker := source.HTTPChecker{URL: server.URL + "/readyz", Timeout: time.Second}
	got, err := checker.Check(t.Context())
	if redirected.Load() || err == nil || got.State != ops.ReadinessUnknown {
		t.Fatalf("探针不应跟随重定向，跳转=%t，结果=%+v，错误=%v", redirected.Load(), got, err)
	}
}

func TestHTTPCheckerDeadlines(t *testing.T) {
	// 父级更短时尊重调用方的截止时间。收到响应头后，读取正文也受超时控制。
	for _, tc := range []struct {
		name          string
		parent, probe time.Duration
		sendHeaders   bool
	}{
		{"probe_deadline", 4 * time.Second, 250 * time.Millisecond, false},
		{"parent_deadline", 250 * time.Millisecond, 4 * time.Second, false},
		{"slow_body", 4 * time.Second, 250 * time.Millisecond, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			canceled := make(chan struct{})
			release := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.sendHeaders {
					w.WriteHeader(http.StatusOK)
					w.(http.Flusher).Flush()
				}
				select {
				case <-r.Context().Done():
					close(canceled)
				case <-release:
				case <-time.After(3 * time.Second):
					t.Error("测试服务未收到取消信号")
				}
			}))
			defer server.Close()
			defer close(release)
			ctx, cancel := context.WithTimeout(t.Context(), tc.parent)
			defer cancel()
			checker := source.HTTPChecker{URL: server.URL + "/readyz", Timeout: tc.probe}
			result, err := checker.Check(ctx)
			if !errors.Is(err, context.DeadlineExceeded) || result.State != ops.ReadinessUnknown || result.Reason != "probe_timeout" || result.ObservedAt != nil {
				t.Fatalf("超时应保留 DeadlineExceeded，得到 %+v, %v", result, err)
			}
			select {
			case <-canceled:
				t.Logf("父级 %s，探针 %s，服务端收到取消信号，状态 %s", tc.parent, tc.probe, result.State)
			case <-time.After(2 * time.Second):
				t.Fatal("服务端请求上下文没有取消")
			}
		})
	}
}

func TestHTTPCheckerInvalidConfig(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("非法配置不应发起请求")
	}))
	defer server.Close()
	for _, checker := range []source.HTTPChecker{
		{URL: "://", Timeout: time.Second},
		{URL: "/readyz", Timeout: time.Second},
		{URL: server.URL + "/readyz", Timeout: 0},
		{URL: server.URL + "/readyz", Timeout: -time.Second},
	} {
		result, err := checker.Check(t.Context())
		if err == nil || result.State != ops.ReadinessUnknown || result.ObservedAt != nil {
			t.Errorf("非法配置应报错，得到 %+v, %v", result, err)
		}
	}
}

func TestHTTPCheckerCanceledInFlight(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 等服务端收到 GET 再取消父任务，避免用 sleep 猜请求是否已发出。
		cancel()
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
			t.Error("调用方取消后，服务端仍在等待")
		}
	}))
	defer server.Close()
	checker := source.HTTPChecker{URL: server.URL + "/readyz", Timeout: 4 * time.Second}
	got, err := ops.CheckReadiness(ctx, checker, 30*time.Second)
	if !errors.Is(err, context.Canceled) || got.State != ops.ReadinessUnknown || got.Reason != "probe_canceled" {
		t.Fatalf("父任务应能中止已经发出的请求，得到 %+v, %v", got, err)
	}
}

func TestHTTPCheckerCanceledBeforeRequest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("请求已经取消，不应访问服务")
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	checker := source.HTTPChecker{URL: server.URL + "/readyz", Timeout: time.Second}
	got, err := checker.Check(ctx)
	if !errors.Is(err, context.Canceled) || got.State != ops.ReadinessUnknown || got.Reason != "probe_canceled" || got.ObservedAt != nil {
		t.Fatalf("应保留取消原因，得到 %+v, %v", got, err)
	}
}
