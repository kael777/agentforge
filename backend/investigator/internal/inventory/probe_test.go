package inventory

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestReadinessProbeExactlyOne(t *testing.T) {
	http := &HTTPProbe{Endpoint: EndpointAdmin, Path: "/readyz"}
	metrics := &MetricsProbe{Endpoint: EndpointMetrics, Metric: "worker_ready"}
	heartbeat := &HeartbeatProbe{}

	// 其他字段保持合法，只改变三个指针的组合。
	tests := []struct {
		name      string
		http      *HTTPProbe
		metrics   *MetricsProbe
		heartbeat *HeartbeatProbe
		wantErr   bool
	}{
		{"none", nil, nil, nil, true},
		{"http", http, nil, nil, false},
		{"metrics", nil, metrics, nil, false},
		{"heartbeat", nil, nil, heartbeat, false},
		{"http_and_metrics", http, metrics, nil, true},
		{"http_and_heartbeat", http, nil, heartbeat, true},
		{"metrics_and_heartbeat", nil, metrics, heartbeat, true},
		{"all_three", http, metrics, heartbeat, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			probe := ReadinessProbe{
				HTTP: tc.http, Metrics: tc.metrics, Heartbeat: tc.heartbeat, MaxAgeSeconds: 30,
			}
			err := probe.Validate()
			t.Logf("HTTP=%t Metrics=%t Heartbeat=%t，校验结果 %v", tc.http != nil, tc.metrics != nil, tc.heartbeat != nil, err)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Validate() err=%v, wantErr=%t", err, tc.wantErr)
			}
			if tc.wantErr && !strings.Contains(err.Error(), "exactly one") {
				t.Errorf("应指出只能选择一种探针，得到 %v", err)
			}
		})
	}
}

func TestReadinessProbeFields(t *testing.T) {
	tests := []struct {
		name      string
		probe     ReadinessProbe
		wantField string
	}{
		{"zero_age", ReadinessProbe{Heartbeat: &HeartbeatProbe{}}, "max_age_seconds"},
		{"negative_age", ReadinessProbe{Heartbeat: &HeartbeatProbe{}, MaxAgeSeconds: -1}, "max_age_seconds"},
		{"business_path", ReadinessProbe{HTTP: &HTTPProbe{EndpointBusiness, "/health/ready"}, MaxAgeSeconds: 1}, ""},
		{"missing_endpoint", ReadinessProbe{HTTP: &HTTPProbe{Path: "/readyz"}, MaxAgeSeconds: 30}, "endpoint"},
		{"http_on_metrics", ReadinessProbe{HTTP: &HTTPProbe{EndpointMetrics, "/readyz"}, MaxAgeSeconds: 30}, "endpoint"},
		{"missing_path", ReadinessProbe{HTTP: &HTTPProbe{Endpoint: EndpointAdmin}, MaxAgeSeconds: 30}, "path"},
		{"relative_path", ReadinessProbe{HTTP: &HTTPProbe{EndpointAdmin, "readyz"}, MaxAgeSeconds: 30}, "path"},
		{"url_in_path", ReadinessProbe{HTTP: &HTTPProbe{EndpointAdmin, "http://node-a/readyz"}, MaxAgeSeconds: 30}, "path"},
		{"authority_in_path", ReadinessProbe{HTTP: &HTTPProbe{EndpointAdmin, "//node-a/readyz"}, MaxAgeSeconds: 30}, "path"},
		{"parent_in_path", ReadinessProbe{HTTP: &HTTPProbe{EndpointAdmin, "/../readyz"}, MaxAgeSeconds: 30}, "path"},
		{"query_in_path", ReadinessProbe{HTTP: &HTTPProbe{EndpointAdmin, "/readyz?x=1"}, MaxAgeSeconds: 30}, "path"},
		{"metrics_on_business", ReadinessProbe{Metrics: &MetricsProbe{EndpointBusiness, "worker_ready"}, MaxAgeSeconds: 30}, "endpoint"},
		{"missing_metric", ReadinessProbe{Metrics: &MetricsProbe{Endpoint: EndpointMetrics}, MaxAgeSeconds: 30}, "metric"},
		{"metric_expression", ReadinessProbe{Metrics: &MetricsProbe{EndpointMetrics, "sum(worker_ready)"}, MaxAgeSeconds: 30}, "metric"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.probe.Validate()
			if tc.wantField == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantField) {
				t.Errorf("应指出字段 %s，得到 %v", tc.wantField, err)
			}
		})
	}
}

func TestReadinessProbeJSON(t *testing.T) {
	for _, raw := range []string{
		`{"http":{"endpoint":"admin","path":"/readyz"},"max_age_seconds":30}`,
		`{"metrics":{"endpoint":"metrics","metric":"worker_ready"},"max_age_seconds":30}`,
		`{"heartbeat":{},"max_age_seconds":30}`,
	} {
		var probe ReadinessProbe
		if err := json.Unmarshal([]byte(raw), &probe); err != nil {
			t.Fatal(err)
		}
		if err := probe.Validate(); err != nil {
			t.Fatalf("有效配置 %s 未通过校验，得到 %v", raw, err)
		}
		data, err := json.Marshal(probe)
		if err != nil {
			t.Fatal(err)
		}
		var got, want any
		if err := json.Unmarshal(data, &got); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(raw), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("JSON 应只保留选中的配置，得到 %s，期望 %s", data, raw)
		}
	}
}

func TestReadinessProbeAgeOverflow(t *testing.T) {
	// 转成 time.Duration 时按纳秒计数，即使秒数能放进 int 也可能溢出。
	const raw = `{"heartbeat":{},"max_age_seconds":9223372037}`
	var probe ReadinessProbe
	if err := json.Unmarshal([]byte(raw), &probe); err == nil && probe.Validate() == nil {
		t.Error("不应接受无法表示为 time.Duration 的有效期")
	}
}

func TestReadinessProbeRejectsUnknownFields(t *testing.T) {
	for _, raw := range []string{
		`{"heartbeat":{},"grpc":{},"max_age_seconds":30}`,
		`{"heartbeat":{"endpoint":"admin"},"max_age_seconds":30}`,
		`{"http":{"endpoint":"admin","path":"/readyz","metric":"worker_ready"},"max_age_seconds":30}`,
	} {
		var probe ReadinessProbe
		if err := json.Unmarshal([]byte(raw), &probe); err == nil {
			t.Errorf("不应忽略未知探针或错放的字段 %s", raw)
		}
	}
}
