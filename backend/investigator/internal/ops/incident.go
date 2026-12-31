package ops

// 当前 15 分钟与前一个等长窗口比较。P95 是整层直方图的估算值。
type HTTPTrend struct {
	RateLimited int `json:"responses_429"`
	P95MS       int `json:"p95_ms"`
	PreviousMS  int `json:"previous_p95_ms"`
}

// 本课只暴露登录路由模板，不接受任意 URL。
type LoginRoute struct {
	Scope      Scope  `json:"scope"`
	Class      string `json:"status_class"`
	Requests   int    `json:"requests"`
	Errors     int    `json:"errors"`
	P95MS      int    `json:"p95_ms"`
	PreviousMS int    `json:"previous_p95_ms"`
}

type Signals struct {
	Scope      Scope `json:"scope"`
	Covered    bool  `json:"covered"`
	Timeouts   int   `json:"timeout"`
	RateLimits int   `json:"rate_limit"`
}

type Pool struct {
	Scope         Scope `json:"scope"`
	Waits         int   `json:"waits"`
	PreviousWaits int   `json:"previous_waits"`
}

type Backup struct {
	Scope Scope  `json:"scope"`
	State string `json:"state"`
}
