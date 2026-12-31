package approval

// Authorize 表示宿主的本地授权判断。实现需要快速返回，不调用网络或回调 Lab。
type Authorize func(actor, verb string, p Plan) bool

// DemoAccess 把角色权限与资源范围相交。找不到明确允许的组合就拒绝。
func DemoAccess(actor, verb string, p Plan) bool {
	if p.Target != "demo/shop" || p.Service != "api" || p.Instance != "api-02" || p.Action != "restart" {
		return false
	}
	switch actor {
	case "agent":
		return verb == "request"
	case "on-call":
		return verb == "approve"
	case "simulator":
		return verb == "simulate"
	default:
		return false
	}
}

func (l *Lab) allowed(actor, verb string) bool {
	// 运行中的权限可以收紧，不能扩大课堂允许的最大范围。
	return l.authorize != nil && DemoAccess(actor, verb, l.plan) && l.authorize(actor, verb, l.plan)
}

func (l *Lab) permitted() bool {
	return l.allowed("agent", "request") && l.allowed("on-call", "approve") && l.allowed("simulator", "simulate")
}
