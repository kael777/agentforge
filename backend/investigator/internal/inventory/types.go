// Package inventory 描述应用、服务和实例的预期部署关系。
package inventory

// Instance 描述一个服务副本在清单中的身份和部署位置。
type Instance struct {
	ID        string     `json:"id"`                  // 在所属服务内唯一，迁移时保持不变。
	Host      string     `json:"host"`                // 引用清单中的主机 ID。
	Endpoints []Endpoint `json:"endpoints,omitempty"` // 无监听端口时可省略。
}

// Endpoint 按用途查找端点，找不到时返回 false。
func (i Instance) Endpoint(name EndpointName) (Endpoint, bool) {
	for _, endpoint := range i.Endpoints {
		if endpoint.Name == name {
			return endpoint, true
		}
	}
	return Endpoint{}, false
}

type ServiceType string

const (
	ServiceTypeAPI       ServiceType = "api"
	ServiceTypeWorker    ServiceType = "worker"
	ServiceTypeScheduler ServiceType = "scheduler"
	ServiceTypeRealtime  ServiceType = "realtime"
	ServiceTypeDatabase  ServiceType = "database"
	ServiceTypeCache     ServiceType = "cache"
)

// Service 描述应用内一个逻辑服务及其计划部署的副本。
type Service struct {
	ID        string          `json:"id"`                  // 在所属应用内唯一。
	Type      ServiceType     `json:"type"`                // 服务职责，如 api 或 worker。
	Protocol  Protocol        `json:"protocol"`            // 业务入口的协议，独立于指标和管理端点。
	MinReady  int             `json:"min_ready"`           // 计划摘流后至少要保留的就绪实例数。
	Readiness *ReadinessProbe `json:"readiness,omitempty"` // 省略表示未配置检查，不能据此推断就绪。
	Instances []Instance      `json:"instances"`           // 每条记录代表一个副本。
}

// Application 将同一应用的服务组织在一起，服务 ID 只需在本应用内唯一。
type Application struct {
	ID                 string    `json:"id"`                             // 在所属环境内唯一。
	DefaultHTTPService string    `json:"default_http_service,omitempty"` // 可选，引用本应用的服务 ID。
	Services           []Service `json:"services"`
}
