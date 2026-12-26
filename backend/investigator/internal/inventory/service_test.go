package inventory

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestServiceJSON(t *testing.T) {
	const raw = `{
		"id": "api", "type": "api", "protocol": "http",
		"min_ready": 2,
		"instances": [
			{"id": "api-01", "host": "node-a", "endpoints": [{"name":"business","protocol":"http","port":15555}]},
			{"id": "api-02", "host": "node-b", "endpoints": [{"name":"business","protocol":"http","port":15555}]},
			{"id": "api-03", "host": "node-c", "endpoints": [{"name":"business","protocol":"http","port":15555}]}
		]
	}`

	var got Service
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	want := []Instance{
		businessInstance("api-01", "node-a", ProtocolHTTP, 15555),
		businessInstance("api-02", "node-b", ProtocolHTTP, 15555),
		businessInstance("api-03", "node-c", ProtocolHTTP, 15555),
	}
	if got.ID != "api" || got.Type != ServiceTypeAPI || got.Protocol != ProtocolHTTP || got.MinReady != 2 || !reflect.DeepEqual(got.Instances, want) {
		t.Errorf("清单中的服务、就绪下限或实例未正确读入，得到 %+v", got)
	}

	data, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"id", "type", "protocol", "min_ready", "instances"} {
		if _, ok := fields[key]; !ok {
			t.Errorf("缺少字段 %q，实际输出 %s", key, data)
		}
	}
}

func TestServiceValidateMinReady(t *testing.T) {
	instances := []Instance{
		businessInstance("api-01", "node-a", ProtocolHTTP, 15555),
		businessInstance("api-02", "node-b", ProtocolHTTP, 15555),
		businessInstance("api-03", "node-c", ProtocolHTTP, 15555),
	}
	tests := []struct {
		name     string
		minReady int
		wantErr  bool
	}{
		{name: "negative", minReady: -1, wantErr: true},
		{name: "zero_or_omitted", minReady: 0, wantErr: true},
		{name: "minimum", minReady: 1},
		{name: "one_spare", minReady: 2},
		{name: "all_required", minReady: 3},
		{name: "exceeds_count", minReady: 4, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := Service{ID: "api", Type: ServiceTypeAPI, Protocol: ProtocolHTTP, MinReady: tc.minReady, Instances: instances}
			err := s.Validate()
			if (err != nil) != tc.wantErr {
				t.Errorf("min_ready=%d, instances=%d: err=%v, wantErr=%t", tc.minReady, len(instances), err, tc.wantErr)
			}
		})
	}
}

func TestServiceValidateDefinition(t *testing.T) {
	one := []Instance{businessInstance("ws-01", "node-a", ProtocolWebSocket, 18090)}
	tests := []struct {
		name    string
		service Service
		wantErr bool
	}{
		{name: "single_replica", service: Service{ID: "ws", Type: ServiceTypeRealtime, Protocol: ProtocolWebSocket, MinReady: 1, Instances: one}},
		{name: "missing_id", service: Service{Type: ServiceTypeRealtime, Protocol: ProtocolWebSocket, MinReady: 1, Instances: one}, wantErr: true},
		{name: "invalid_id", service: Service{ID: "shop/ws", Type: ServiceTypeRealtime, Protocol: ProtocolWebSocket, MinReady: 1, Instances: one}, wantErr: true},
		{name: "missing_instances", service: Service{ID: "ws", Type: ServiceTypeRealtime, Protocol: ProtocolWebSocket, MinReady: 1}, wantErr: true},
		{name: "empty_instances", service: Service{ID: "ws", Type: ServiceTypeRealtime, Protocol: ProtocolWebSocket, MinReady: 1, Instances: []Instance{}}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.service.Validate()
			if (err != nil) != tc.wantErr {
				t.Errorf("Service.Validate() err=%v, wantErr=%t", err, tc.wantErr)
			}
		})
	}
}

func TestServiceEndpointContract(t *testing.T) {
	metrics := Endpoint{Name: EndpointMetrics, Protocol: ProtocolHTTP, Port: 19091}
	http := Endpoint{Name: EndpointBusiness, Protocol: ProtocolHTTP, Port: 15555}
	grpc := Endpoint{Name: EndpointBusiness, Protocol: ProtocolGRPC, Port: 50051}
	tcp := Endpoint{Name: EndpointBusiness, Protocol: ProtocolTCP, Port: 5432}
	tests := []struct {
		name      string
		role      ServiceType
		protocol  Protocol
		endpoints []Endpoint
		wantErr   bool
	}{
		{"worker_without_listeners", ServiceTypeWorker, ProtocolNone, nil, false},
		{"worker_with_metrics", ServiceTypeWorker, ProtocolNone, []Endpoint{metrics}, false},
		{"scheduler_without_listeners", ServiceTypeScheduler, ProtocolNone, nil, false},
		{"worker_with_http_business", ServiceTypeWorker, ProtocolHTTP, []Endpoint{http}, false},
		{"metrics_before_business", ServiceTypeAPI, ProtocolHTTP, []Endpoint{metrics, http}, false},
		{"grpc_with_http_metrics", ServiceTypeAPI, ProtocolGRPC, []Endpoint{metrics, grpc}, false},
		{"database_tcp", ServiceTypeDatabase, ProtocolTCP, []Endpoint{tcp}, false},
		{"cache_tcp", ServiceTypeCache, ProtocolTCP, []Endpoint{tcp}, false},
		{"missing_type", "", ProtocolHTTP, []Endpoint{http}, true},
		{"unknown_type", "unknown", ProtocolHTTP, []Endpoint{http}, true},
		{"missing_protocol", ServiceTypeWorker, "", nil, true},
		{"unknown_protocol", ServiceTypeAPI, "htp", []Endpoint{http}, true},
		{"none_with_business", ServiceTypeWorker, ProtocolNone, []Endpoint{http}, true},
		{"missing_business", ServiceTypeAPI, ProtocolHTTP, nil, true},
		{"metrics_cannot_replace_business", ServiceTypeAPI, ProtocolHTTP, []Endpoint{metrics}, true},
		{"business_protocol_mismatch", ServiceTypeAPI, ProtocolHTTP, []Endpoint{metrics, grpc}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := Service{
				ID: "orders", Type: tc.role, Protocol: tc.protocol, MinReady: 1,
				Instances: []Instance{{ID: "orders-01", Host: "node-a", Endpoints: tc.endpoints}},
			}
			if err := s.Validate(); (err != nil) != tc.wantErr {
				t.Errorf("Service.Validate() err=%v, wantErr=%t", err, tc.wantErr)
			}
		})
	}
}

func TestServiceChecksEveryBusinessEndpoint(t *testing.T) {
	s := Service{
		ID: "api", Type: ServiceTypeAPI, Protocol: ProtocolHTTP, MinReady: 1,
		Instances: []Instance{
			businessInstance("api-01", "node-a", ProtocolHTTP, 15555),
			businessInstance("api-02", "node-b", ProtocolGRPC, 50051),
		},
	}
	err := s.Validate()
	if err == nil {
		t.Fatal("第二个实例的业务协议不匹配")
	}
	for _, detail := range []string{"api-02", "business", "grpc", "http"} {
		if !strings.Contains(err.Error(), detail) {
			t.Errorf("错误缺少 %q，得到 %v", detail, err)
		}
	}
}

func TestServiceReadiness(t *testing.T) {
	admin := Endpoint{Name: EndpointAdmin, Protocol: ProtocolHTTP, Port: 19092}
	metrics := Endpoint{Name: EndpointMetrics, Protocol: ProtocolHTTP, Port: 19091}
	tcpAdmin := Endpoint{Name: EndpointAdmin, Protocol: ProtocolTCP, Port: 19092}
	httpProbe := &ReadinessProbe{HTTP: &HTTPProbe{EndpointAdmin, "/readyz"}, MaxAgeSeconds: 30}
	metricsProbe := &ReadinessProbe{Metrics: &MetricsProbe{EndpointMetrics, "worker_ready"}, MaxAgeSeconds: 30}
	heartbeat := &ReadinessProbe{Heartbeat: &HeartbeatProbe{}, MaxAgeSeconds: 30}
	both := &ReadinessProbe{HTTP: httpProbe.HTTP, Heartbeat: heartbeat.Heartbeat, MaxAgeSeconds: 30}

	// 无业务入口的 Worker 仍可通过管理端口、指标或心跳检查。
	tests := []struct {
		name       string
		readiness  *ReadinessProbe
		endpoints  []Endpoint
		wantDetail string
	}{
		{"optional", nil, nil, ""},
		{"empty", &ReadinessProbe{}, nil, "exactly one"},
		{"two_kinds", both, []Endpoint{admin}, "exactly one"},
		{"heartbeat", heartbeat, nil, ""},
		{"http", httpProbe, []Endpoint{metrics, admin}, ""},
		{"missing_admin", httpProbe, []Endpoint{metrics}, "admin"},
		{"missing_metrics", metricsProbe, []Endpoint{admin}, "metrics"},
		{"wrong_protocol", httpProbe, []Endpoint{tcpAdmin}, "tcp"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := Service{
				ID: "mailer", Type: ServiceTypeWorker, Protocol: ProtocolNone, MinReady: 1,
				Readiness: tc.readiness,
				Instances: []Instance{{ID: "worker-01", Host: "node-a", Endpoints: tc.endpoints}},
			}
			err := s.Validate()
			if tc.wantDetail == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil {
				t.Fatal("应拒绝无效的探针配置")
			}
			for _, detail := range []string{"mailer", "readiness", tc.wantDetail} {
				if !strings.Contains(err.Error(), detail) {
					t.Errorf("错误缺少 %q，得到 %v", detail, err)
				}
			}
		})
	}
}

func TestServiceReadinessChecksEveryReplica(t *testing.T) {
	const raw = `{
		"id":"api","type":"api","protocol":"http","min_ready":1,
		"readiness":{"http":{"endpoint":"admin","path":"/readyz"},"max_age_seconds":30},
		"instances":[
			{"id":"api-01","host":"node-a","endpoints":[
				{"name":"business","protocol":"http","port":15555},
				{"name":"admin","protocol":"http","port":19092}]},
			{"id":"api-02","host":"node-b","endpoints":[
				{"name":"business","protocol":"http","port":15555}]}
		]
	}`
	var s Service
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatal(err)
	}
	err := s.Validate()
	if err == nil || !strings.Contains(err.Error(), "api-02") || !strings.Contains(err.Error(), "admin") {
		t.Fatalf("应指出第二个副本缺少 admin 端点，得到 %v", err)
	}
	t.Logf("如预期定位到缺少端点的副本，%v", err)
	// 同一种探针按用途找端点，副本之间允许端口号不同。
	s.Instances[1].Endpoints = append(s.Instances[1].Endpoints, Endpoint{Name: EndpointAdmin, Protocol: ProtocolHTTP, Port: 29092})
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestServiceValidateWrapsInstanceError(t *testing.T) {
	s := Service{
		ID: "api", Type: ServiceTypeAPI, Protocol: ProtocolHTTP,
		MinReady: 1,
		Instances: []Instance{
			businessInstance("api-01", "node-a", ProtocolHTTP, 15555),
			businessInstance("api-02", "node-b", ProtocolHTTP, 0),
		},
	}

	// 即使第一条记录已经满足数量下限，第二条配置也必须合法。
	err := s.Validate()
	if err == nil {
		t.Fatal("未发现第二个实例的非法端口")
	}
	if !strings.Contains(err.Error(), "api-02") || !strings.Contains(err.Error(), "port") {
		t.Errorf("错误应指出具体实例和字段，得到 %v", err)
	}
	if errors.Unwrap(err) == nil {
		t.Errorf("丢失了底层实例的校验错误，得到 %v", err)
	}
}

func TestServiceValidateInstanceIDs(t *testing.T) {
	s := Service{
		ID: "api", Type: ServiceTypeAPI, Protocol: ProtocolHTTP,
		MinReady: 2,
		Instances: []Instance{
			businessInstance("api-01", "node-a", ProtocolHTTP, 15555),
			businessInstance("api-02", "node-a", ProtocolHTTP, 15556),
			businessInstance("api-03", "node-b", ProtocolHTTP, 15555),
		},
	}
	if err := s.Validate(); err != nil {
		t.Fatalf("同一主机上可以部署不同端口的副本，得到 %v", err)
	}

	// 第一条和第三条位于不同主机，但同一服务内仍不能重名。
	s.Instances[2].ID = "api-01"
	err := s.Validate()
	if err == nil || !strings.Contains(err.Error(), "api-01") {
		t.Fatalf("应指出重复的实例 ID api-01，得到 %v", err)
	}
}
