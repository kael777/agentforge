package inventory

import (
	"encoding/json"
	"reflect"
	"testing"
)

// 单业务端点样本，供 Service 和 Application 的测试共用。
func businessInstance(id, host string, protocol Protocol, port int) Instance {
	return Instance{
		ID:        id,
		Host:      host,
		Endpoints: []Endpoint{{Name: EndpointBusiness, Protocol: protocol, Port: port}},
	}
}

func TestInstanceFromJSON(t *testing.T) {
	const raw = `{"id":"api-02","host":"node-b","endpoints":[
		{"name":"business","protocol":"http","port":15555}
	]}`
	var got Instance
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	want := businessInstance("api-02", "node-b", ProtocolHTTP, 15555)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestInstanceJSONKeys(t *testing.T) {
	instance := businessInstance("api-02", "node-b", ProtocolHTTP, 15555)
	data, err := json.Marshal(instance)
	if err != nil {
		t.Fatal(err)
	}
	// 比较 JSON 数据本身，不依赖字段顺序。
	var got, want any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	const raw = `{"id":"api-02","host":"node-b","endpoints":[
		{"name":"business","protocol":"http","port":15555}
	]}`
	if err := json.Unmarshal([]byte(raw), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %s, want %s", data, raw)
	}
}

func TestInstanceEndpointRules(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantErr bool
	}{
		{"no_listeners", `{"id":"worker-01","host":"node-b"}`, false},
		{"empty_listeners", `{"id":"worker-01","host":"node-b","endpoints":[]}`, false},
		{"metrics_only", `{"id":"worker-01","host":"node-b","endpoints":[
			{"name":"metrics","protocol":"http","port":19091}]}`, false},
		{"separate_listeners", `{"id":"api-01","host":"node-b","endpoints":[
			{"name":"metrics","protocol":"http","port":19091},
			{"name":"business","protocol":"http","port":15555},
			{"name":"admin","protocol":"http","port":19092}]}`, false},
		{"invalid_second_endpoint", `{"id":"api-01","host":"node-b","endpoints":[
			{"name":"business","protocol":"http","port":15555},
			{"name":"metrics","protocol":"http","port":0}]}`, true},
		{"duplicate_name", `{"id":"api-01","host":"node-b","endpoints":[
			{"name":"business","protocol":"http","port":15555},
			{"name":"business","protocol":"http","port":15556}]}`, true},
		{"duplicate_port", `{"id":"api-01","host":"node-b","endpoints":[
			{"name":"business","protocol":"grpc","port":15555},
			{"name":"metrics","protocol":"http","port":15555}]}`, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var instance Instance
			if err := json.Unmarshal([]byte(tc.raw), &instance); err != nil {
				t.Fatal(err)
			}
			if err := instance.Validate(); (err != nil) != tc.wantErr {
				t.Errorf("Instance.Validate() err=%v, wantErr=%t", err, tc.wantErr)
			}
		})
	}
}

func TestInstanceEndpoint(t *testing.T) {
	metrics := Endpoint{Name: EndpointMetrics, Protocol: ProtocolHTTP, Port: 19091}
	business := Endpoint{Name: EndpointBusiness, Protocol: ProtocolHTTP, Port: 15555}
	instance := Instance{ID: "api-01", Host: "node-a", Endpoints: []Endpoint{metrics, business}}

	if got, ok := instance.Endpoint(EndpointBusiness); !ok || got != business {
		t.Errorf("应按用途找到业务端点，得到 %+v, ok=%t", got, ok)
	}
	if got, ok := instance.Endpoint(EndpointAdmin); ok {
		t.Errorf("不存在管理端点，得到 %+v", got)
	}
}

func TestInstanceRejectsLegacyPort(t *testing.T) {
	// 防止旧版 port 被静默丢弃，导致有端口的实例被当成无监听的 Worker。
	for _, raw := range []string{
		`{"id":"worker-01","host":"node-b","port":15555}`,
		`{"id":"worker-01","host":"node-b","port":15555,"endpoints":[]}`,
	} {
		var instance Instance
		if err := json.Unmarshal([]byte(raw), &instance); err == nil {
			t.Errorf("不应接受旧格式 %s", raw)
		}
	}
}
