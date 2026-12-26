package inventory

import (
	"errors"
	"fmt"
	"math"
	"path"
	"regexp"
	"time"
)

// ReadinessProbe 描述服务各副本共用的就绪检查策略。
type ReadinessProbe struct {
	HTTP          *HTTPProbe      `json:"http,omitempty"`
	Metrics       *MetricsProbe   `json:"metrics,omitempty"`
	Heartbeat     *HeartbeatProbe `json:"heartbeat,omitempty"`
	MaxAgeSeconds int             `json:"max_age_seconds"` // 观测结果的有效期，和请求超时分开。
}

type HTTPProbe struct {
	Endpoint EndpointName `json:"endpoint"`
	Path     string       `json:"path"`
}

type MetricsProbe struct {
	Endpoint EndpointName `json:"endpoint"`
	Metric   string       `json:"metric"`
}

// HeartbeatProbe 由实例主动上报，无需监听端点。
type HeartbeatProbe struct{}

// 仅允许固定路径和单个指标名。主机、端口由实例提供。
var (
	probePathPattern  = regexp.MustCompile(`^/[a-zA-Z0-9_./-]*$`)
	metricNamePattern = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*$`)
)

// Validate 检查探针配置本身。具体副本有没有对应端点，由 Service 校验。
func (p ReadinessProbe) Validate() error {
	// 三个独立的 if 才能发现多选。else if 会在第一次命中后停止。
	count := 0
	if p.HTTP != nil {
		count++
	}
	if p.Metrics != nil {
		count++
	}
	if p.Heartbeat != nil {
		count++
	}
	if count != 1 {
		return fmt.Errorf("expected exactly one of http, metrics, heartbeat, got %d", count)
	}
	if p.MaxAgeSeconds <= 0 || int64(p.MaxAgeSeconds) > math.MaxInt64/int64(time.Second) {
		return errors.New("max_age_seconds must be positive and fit in time.Duration")
	}

	switch {
	case p.HTTP != nil:
		if p.HTTP.Endpoint != EndpointAdmin && p.HTTP.Endpoint != EndpointBusiness {
			return errors.New("http.endpoint must be admin or business")
		}
		if !probePathPattern.MatchString(p.HTTP.Path) || path.Clean(p.HTTP.Path) != p.HTTP.Path {
			return errors.New("http.path must be a clean absolute path such as /readyz")
		}
	case p.Metrics != nil:
		if p.Metrics.Endpoint != EndpointMetrics {
			return errors.New("metrics.endpoint must be metrics")
		}
		if !metricNamePattern.MatchString(p.Metrics.Metric) {
			return errors.New("metrics.metric must be a single metric name")
		}
	}
	return nil
}

// validateEndpoint 在 Validate 通过后检查具体副本。心跳不依赖监听端口。
func (p ReadinessProbe) validateEndpoint(instance Instance) error {
	var name EndpointName
	switch {
	case p.HTTP != nil:
		name = p.HTTP.Endpoint
	case p.Metrics != nil:
		name = p.Metrics.Endpoint
	case p.Heartbeat != nil:
		return nil
	}

	endpoint, ok := instance.Endpoint(name)
	if !ok {
		return fmt.Errorf("missing endpoint %q", name)
	}
	if endpoint.Protocol != ProtocolHTTP {
		return fmt.Errorf("endpoint %q requires http, got %q", name, endpoint.Protocol)
	}
	return nil
}
