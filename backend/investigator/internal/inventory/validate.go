package inventory

import (
	"errors"
	"fmt"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

// Validate 只检查实例自身的字段。Service 检查实例 ID 唯一性，Inventory 检查主机引用。
func (i Instance) Validate() error {
	if !ops.ValidResourceName(i.ID) {
		return errors.New("invalid instance id: expected a lowercase letter followed by lowercase letters, digits or hyphens")
	}
	if !ops.ValidResourceName(i.Host) {
		return errors.New("invalid instance host: expected a host ID starting with a lowercase letter and containing only a-z, 0-9 or hyphens")
	}
	names := make(map[EndpointName]bool)
	ports := make(map[int]EndpointName)
	for index, endpoint := range i.Endpoints {
		if err := endpoint.Validate(); err != nil {
			return fmt.Errorf("endpoints[%d] (%q): %w", index, endpoint.Name, err)
		}
		if names[endpoint.Name] {
			return fmt.Errorf("duplicate endpoint name %q", endpoint.Name)
		}
		if other, exists := ports[endpoint.Port]; exists {
			return fmt.Errorf("endpoints %q and %q share port %d", other, endpoint.Name, endpoint.Port)
		}
		names[endpoint.Name] = true
		ports[endpoint.Port] = endpoint.Name
	}
	return nil
}

// Validate 检查服务的部署配置，不读取实时就绪状态。
func (s Service) Validate() error {
	if !ops.ValidResourceName(s.ID) {
		return errors.New("invalid service id: expected a lowercase letter followed by lowercase letters, digits or hyphens")
	}
	switch s.Type {
	case ServiceTypeAPI, ServiceTypeWorker, ServiceTypeScheduler, ServiceTypeRealtime, ServiceTypeDatabase, ServiceTypeCache:
	default:
		return fmt.Errorf("service %q: unknown type %q", s.ID, s.Type)
	}
	if s.Protocol != ProtocolNone && !s.Protocol.isListener() {
		return fmt.Errorf("service %q: unknown protocol %q", s.ID, s.Protocol)
	}
	if len(s.Instances) == 0 {
		return fmt.Errorf("service %q: at least one instance is required", s.ID)
	}
	if s.MinReady < 1 || s.MinReady > len(s.Instances) {
		return fmt.Errorf("service %q: min_ready must be between 1 and %d, got %d", s.ID, len(s.Instances), s.MinReady)
	}
	// 共享配置只校验一次，端点引用则必须逐个副本检查。
	if s.Readiness != nil {
		if err := s.Readiness.Validate(); err != nil {
			return fmt.Errorf("service %q: readiness: %w", s.ID, err)
		}
	}

	// 记录每个 ID 首次出现的位置，重名时能同时定位两条配置。
	seen := make(map[string]int, len(s.Instances))
	for index, instance := range s.Instances {
		if err := instance.Validate(); err != nil {
			return fmt.Errorf("service %q: instances[%d] (%q): %w", s.ID, index, instance.ID, err)
		}
		if err := s.validateBusinessEndpoint(instance); err != nil {
			return fmt.Errorf("service %q: instances[%d] (%q): %w", s.ID, index, instance.ID, err)
		}
		if s.Readiness != nil {
			if err := s.Readiness.validateEndpoint(instance); err != nil {
				return fmt.Errorf("service %q: instances[%d] (%q): readiness: %w", s.ID, index, instance.ID, err)
			}
		}
		if first, exists := seen[instance.ID]; exists {
			return fmt.Errorf("service %q: duplicate instance id %q at instances[%d] and instances[%d]", s.ID, instance.ID, first, index)
		}
		seen[instance.ID] = index
	}
	return nil
}

// 只有服务知道每个副本应该提供什么业务入口。指标和管理端点不参与匹配。
func (s Service) validateBusinessEndpoint(instance Instance) error {
	business, ok := instance.Endpoint(EndpointBusiness)
	if s.Protocol == ProtocolNone {
		if ok {
			return errors.New("protocol none forbids a business endpoint")
		}
		return nil
	}
	if !ok {
		return fmt.Errorf("missing business endpoint for protocol %q", s.Protocol)
	}
	if business.Protocol != s.Protocol {
		return fmt.Errorf("business endpoint requires protocol %q, got %q", s.Protocol, business.Protocol)
	}
	return nil
}

// Validate 检查应用内的服务及默认 HTTP 服务引用。应用 ID 的唯一性由 Inventory 检查。
func (a Application) Validate() error {
	if !ops.ValidResourceName(a.ID) {
		return errors.New("invalid application id: expected a lowercase letter followed by lowercase letters, digits or hyphens")
	}
	if len(a.Services) == 0 {
		return fmt.Errorf("application %q: at least one service is required", a.ID)
	}

	// 索引只属于当前应用。不同应用可以各自拥有名为 api 的服务。
	seen := make(map[string]int, len(a.Services))
	for index, service := range a.Services {
		if err := service.Validate(); err != nil {
			return fmt.Errorf("application %q: services[%d]: %w", a.ID, index, err)
		}
		if first, exists := seen[service.ID]; exists {
			return fmt.Errorf("application %q: duplicate service id %q at services[%d] and services[%d]", a.ID, service.ID, first, index)
		}
		seen[service.ID] = index
	}

	// 收齐全部服务后再检查引用，默认服务可以出现在列表的任意位置。
	if a.DefaultHTTPService != "" {
		index, exists := seen[a.DefaultHTTPService]
		if !exists {
			return fmt.Errorf("application %q: default_http_service %q does not match any service", a.ID, a.DefaultHTTPService)
		}
		service := a.Services[index]
		if service.Protocol != ProtocolHTTP {
			return fmt.Errorf("application %q: default_http_service %q requires HTTP business protocol, got %q", a.ID, service.ID, service.Protocol)
		}
	}
	return nil
}
