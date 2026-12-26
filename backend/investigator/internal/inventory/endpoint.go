package inventory

import "fmt"

// Protocol 是通信协议。none 仅用于没有业务入口的服务。
type Protocol string

const (
	ProtocolNone      Protocol = "none"
	ProtocolHTTP      Protocol = "http"
	ProtocolGRPC      Protocol = "grpc"
	ProtocolWebSocket Protocol = "websocket"
	ProtocolTCP       Protocol = "tcp"
)

// EndpointName 表示端点的用途。业务请求只能使用 business。
type EndpointName string

const (
	EndpointBusiness EndpointName = "business"
	EndpointMetrics  EndpointName = "metrics"
	EndpointAdmin    EndpointName = "admin"
)

// Endpoint 描述实例的一处监听端口。主机由所属实例指定。
type Endpoint struct {
	Name     EndpointName `json:"name"`
	Protocol Protocol     `json:"protocol"`
	Port     int          `json:"port"`
}

func (p Protocol) isListener() bool {
	switch p {
	case ProtocolHTTP, ProtocolGRPC, ProtocolWebSocket, ProtocolTCP:
		return true
	default:
		return false
	}
}

// Validate 检查单个端点，不涉及服务的业务协议。
func (e Endpoint) Validate() error {
	switch e.Name {
	case EndpointBusiness, EndpointMetrics, EndpointAdmin:
	default:
		return fmt.Errorf("unknown endpoint name %q", e.Name)
	}
	if !e.Protocol.isListener() {
		return fmt.Errorf("invalid listener protocol %q", e.Protocol)
	}
	if e.Name == EndpointMetrics && e.Protocol != ProtocolHTTP {
		return fmt.Errorf("metrics requires http, got %q", e.Protocol)
	}
	if e.Port < 1 || e.Port > 65535 {
		return fmt.Errorf("port must be between 1 and 65535, got %d", e.Port)
	}
	return nil
}
