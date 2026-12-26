package inventory

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

func TestApplicationJSON(t *testing.T) {
	// 默认服务放在第二位，避免把列表顺序误当成选择规则。
	const raw = `{
		"id": "shop",
		"default_http_service": "api",
		"services": [
			{"id": "catalog", "type": "api", "protocol": "http", "min_ready": 1, "instances": [
				{"id": "catalog-01", "host": "node-b", "endpoints": [{"name":"business","protocol":"http","port":15556}]}
			]},
			{"id": "api", "type": "api", "protocol": "http", "min_ready": 1, "instances": [
				{"id": "api-01", "host": "node-a", "endpoints": [{"name":"business","protocol":"http","port":15555}]}
			]}
		]
	}`

	var app Application
	if err := json.Unmarshal([]byte(raw), &app); err != nil {
		t.Fatal(err)
	}
	if app.ID != "shop" || app.DefaultHTTPService != "api" {
		t.Errorf("应用 ID = %q，默认 HTTP 服务 = %q，期望 shop 和 api", app.ID, app.DefaultHTTPService)
	}
	if len(app.Services) != 2 || app.Services[0].ID != "catalog" || app.Services[1].ID != "api" {
		t.Fatalf("服务列表应包含 catalog 和 api，得到 %+v", app.Services)
	}

	data, err := json.Marshal(app)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"id", "default_http_service", "services"} {
		if _, ok := fields[key]; !ok {
			t.Errorf("缺少字段 %q，实际输出 %s", key, data)
		}
	}
}

func TestApplicationValidate(t *testing.T) {
	api := Service{
		ID: "api", Type: ServiceTypeAPI, Protocol: ProtocolHTTP, MinReady: 1,
		Instances: []Instance{businessInstance("api-01", "node-a", ProtocolHTTP, 15555)},
	}
	catalog := Service{
		ID: "catalog", Type: ServiceTypeAPI, Protocol: ProtocolHTTP, MinReady: 1,
		Instances: []Instance{businessInstance("catalog-01", "node-b", ProtocolHTTP, 15556)},
	}
	tests := []struct {
		name    string
		app     Application
		wantErr bool
	}{
		{
			name: "default_is_second_service",
			app:  Application{ID: "shop", DefaultHTTPService: "api", Services: []Service{catalog, api}},
		},
		{
			name: "no_default",
			app:  Application{ID: "shop", Services: []Service{catalog, api}},
		},
		{
			name: "another_application_can_also_have_api",
			app:  Application{ID: "blog", DefaultHTTPService: "api", Services: []Service{api}},
		},
		{
			name:    "empty_id",
			app:     Application{Services: []Service{api}},
			wantErr: true,
		},
		{
			name:    "invalid_id",
			app:     Application{ID: "demo/shop", Services: []Service{api}},
			wantErr: true,
		},
		{
			name:    "missing_services",
			app:     Application{ID: "shop"},
			wantErr: true,
		},
		{
			name:    "empty_services",
			app:     Application{ID: "shop", Services: []Service{}},
			wantErr: true,
		},
		{
			name:    "duplicate_service_id",
			app:     Application{ID: "shop", Services: []Service{api, catalog, api}},
			wantErr: true,
		},
		{
			name:    "default_only_exists_in_another_app",
			app:     Application{ID: "blog", DefaultHTTPService: "catalog", Services: []Service{api}},
			wantErr: true,
		},
		{
			name:    "instance_id_is_not_a_service_id",
			app:     Application{ID: "shop", DefaultHTTPService: "api-01", Services: []Service{api}},
			wantErr: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.app.Validate()
			if (err != nil) != tc.wantErr {
				t.Errorf("Application.Validate() err=%v, wantErr=%t", err, tc.wantErr)
			}
		})
	}
}

func TestWorkerMetricsOnly(t *testing.T) {
	data, err := os.ReadFile("testdata/worker.json")
	if err != nil {
		t.Fatal(err)
	}
	var worker Service
	if err := json.Unmarshal(data, &worker); err != nil {
		t.Fatal(err)
	}

	app := Application{ID: "shop", Services: []Service{worker}}
	if err := app.Validate(); err != nil {
		t.Fatal(err)
	}
	if worker.Readiness == nil || worker.Readiness.Metrics == nil || worker.Readiness.Metrics.Metric != "worker_ready" {
		t.Fatalf("示例应通过 worker_ready 指标检查就绪，得到 %+v", worker.Readiness)
	}
	instance := worker.Instances[0]
	if _, ok := instance.Endpoint(EndpointBusiness); ok {
		t.Fatal("这个 Worker 不提供业务入口")
	}
	metrics, ok := instance.Endpoint(EndpointMetrics)
	if !ok || metrics.Protocol != ProtocolHTTP || metrics.Port != 19091 {
		t.Fatalf("缺少预期的 HTTP 指标端点，得到 %+v", metrics)
	}
	t.Logf("%s 业务协议为 %s，指标端点为 %s://%s:%d", worker.ID, worker.Protocol, metrics.Protocol, instance.Host, metrics.Port)

	app.DefaultHTTPService = worker.ID
	err = app.Validate()
	if err == nil || !strings.Contains(err.Error(), "default_http_service") {
		t.Fatalf("HTTP 指标端点不能充当应用的默认业务入口，得到 %v", err)
	}
	t.Logf("如预期拒绝将此 Worker 设为默认 HTTP 服务，%v", err)
}

func TestApplicationRequiresHTTPBusinessProtocol(t *testing.T) {
	instance := businessInstance("api-01", "node-a", ProtocolGRPC, 50051)
	instance.Endpoints = append(instance.Endpoints, Endpoint{Name: EndpointAdmin, Protocol: ProtocolHTTP, Port: 19092})
	api := Service{ID: "api", Type: ServiceTypeAPI, Protocol: ProtocolGRPC, MinReady: 1, Instances: []Instance{instance}}
	app := Application{ID: "shop", Services: []Service{api}}
	if err := app.Validate(); err != nil {
		t.Fatal(err)
	}

	app.DefaultHTTPService = api.ID
	if err := app.Validate(); err == nil || !strings.Contains(err.Error(), "default_http_service") {
		t.Fatalf("API 的业务协议为 gRPC，管理端点使用 HTTP 也不能成为默认 HTTP 服务，得到 %v", err)
	}
}

func TestApplicationValidateWrapsInstanceError(t *testing.T) {
	// 默认服务正常时，其他服务也必须通过校验。
	app := Application{
		ID: "shop", DefaultHTTPService: "api",
		Services: []Service{
			{ID: "api", Type: ServiceTypeAPI, Protocol: ProtocolHTTP, MinReady: 1, Instances: []Instance{businessInstance("api-01", "node-a", ProtocolHTTP, 15555)}},
			{ID: "catalog", Type: ServiceTypeAPI, Protocol: ProtocolHTTP, MinReady: 1, Instances: []Instance{businessInstance("catalog-01", "node-b", ProtocolHTTP, 0)}},
		},
	}
	err := app.Validate()
	if err == nil {
		t.Fatal("未发现非默认服务中端口为 0 的实例")
	}
	t.Logf("逐层定位配置错误：%v", err)
	for _, detail := range []string{"shop", "catalog", "catalog-01", "port"} {
		if !strings.Contains(err.Error(), detail) {
			t.Errorf("错误缺少 %q，得到 %v", detail, err)
		}
	}
	if errors.Unwrap(errors.Unwrap(err)) == nil {
		t.Errorf("应保留从应用到服务再到实例的错误链，得到 %v", err)
	}
}
