package inventory

import "testing"

func TestEndpointValidate(t *testing.T) {
	tests := []struct {
		name     string
		endpoint Endpoint
		wantErr  bool
	}{
		{"http", Endpoint{EndpointBusiness, ProtocolHTTP, 15555}, false},
		{"grpc", Endpoint{EndpointBusiness, ProtocolGRPC, 19090}, false},
		{"websocket", Endpoint{EndpointBusiness, ProtocolWebSocket, 18090}, false},
		{"tcp", Endpoint{EndpointBusiness, ProtocolTCP, 6379}, false},
		{"metrics", Endpoint{EndpointMetrics, ProtocolHTTP, 19091}, false},
		{"admin", Endpoint{EndpointAdmin, ProtocolHTTP, 19092}, false},
		{"missing_name", Endpoint{"", ProtocolHTTP, 80}, true},
		{"unknown_name", Endpoint{"metrcis", ProtocolHTTP, 80}, true},
		{"unknown_protocol", Endpoint{EndpointBusiness, "invalid", 80}, true},
		{"none_is_not_a_listener", Endpoint{EndpointBusiness, ProtocolNone, 80}, true},
		{"metrics_requires_http", Endpoint{EndpointMetrics, ProtocolTCP, 19091}, true},
		{"negative_port", Endpoint{EndpointBusiness, ProtocolHTTP, -1}, true},
		{"missing_or_zero_port", Endpoint{EndpointBusiness, ProtocolHTTP, 0}, true},
		{"minimum_port", Endpoint{EndpointBusiness, ProtocolHTTP, 1}, false},
		{"maximum_port", Endpoint{EndpointBusiness, ProtocolHTTP, 65535}, false},
		{"port_too_large", Endpoint{EndpointBusiness, ProtocolHTTP, 65536}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.endpoint.Validate()
			if (err != nil) != tc.wantErr {
				t.Errorf("Endpoint.Validate() err=%v, wantErr=%t", err, tc.wantErr)
			}
		})
	}
}
