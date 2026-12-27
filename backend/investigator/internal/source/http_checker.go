package source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

// HTTPChecker 针对 AgentForge 管理端口的 /readyz。URL 由宿主预先绑定。
type HTTPChecker struct {
	URL     string
	Timeout time.Duration
}

var _ ops.ReadinessChecker = HTTPChecker{}

// 不跟随跳转。检查的对象始终是宿主选定的那个端点。
var readinessClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Check 的超时覆盖建立连接、等待响应头和读取正文。
func (c HTTPChecker) Check(ctx context.Context) (ops.ReadinessResult, error) {
	if err := ctx.Err(); err != nil {
		return ops.ProbeFailure(err)
	}
	if c.Timeout <= 0 {
		return ops.ProbeFailure(errors.New("HTTP probe timeout must be positive"))
	}
	probeCtx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, c.URL, nil)
	if err != nil {
		return ops.ProbeFailure(err)
	}
	resp, err := readinessClient.Do(req)
	if err != nil {
		return ops.ProbeFailure(err)
	}
	defer resp.Body.Close()

	return readReadyz(resp)
}

// readReadyz 只接受 API 和 WS 管理端点约定的状态码与 JSON 组合。
func readReadyz(resp *http.Response) (ops.ReadinessResult, error) {
	const maxBytes = 4 * 1024
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		return ops.ProbeFailure(err)
	}
	if len(body) > maxBytes {
		return ops.ProbeFailure(errors.New("readyz response too large"))
	}
	var payload struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ops.ProbeFailure(fmt.Errorf("decode readyz: %w", err))
	}

	at := time.Now().UTC()
	result := ops.ReadinessResult{ObservedAt: &at}
	switch {
	case resp.StatusCode == http.StatusOK && payload.Status == "ok":
		result.State = ops.ReadinessReady
	case resp.StatusCode == http.StatusServiceUnavailable && payload.Status == "error":
		result.State, result.Reason = ops.ReadinessNotReady, "service_unavailable"
	case resp.StatusCode == http.StatusServiceUnavailable && payload.Status == "shutting_down":
		result.State, result.Reason = ops.ReadinessNotReady, "shutting_down"
	default:
		return ops.ProbeFailure(fmt.Errorf("unexpected readyz response (HTTP %d)", resp.StatusCode))
	}
	return result, nil
}
