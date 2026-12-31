package ops

import (
	"context"
	"slices"
	"time"
)

// Scope 由宿主绑定。模型没有修改目标、成员或时间窗口的参数。
type Scope struct {
	Target      string    `json:"target"`
	Service     string    `json:"service"`
	InstanceIDs []string  `json:"instance_ids"`
	GatewayIDs  []string  `json:"gateway_ids"`
	Revision    int       `json:"revision"`
	StartUTC    time.Time `json:"start_utc"`
	EndUTC      time.Time `json:"end_utc"`
}

func (s Scope) Clone() Scope {
	s.InstanceIDs = slices.Clone(s.InstanceIDs)
	s.GatewayIDs = slices.Clone(s.GatewayIDs)
	return s
}

type Counts struct {
	Requests  int `json:"requests"`
	Errors5xx int `json:"errors_5xx"`
}

// API 和网关是同一批流量在不同位置的观测，不相加。
type Overview struct {
	Scope    Scope      `json:"scope"`
	API      Counts     `json:"api"`
	Gateways Counts     `json:"gateways"`
	Trend    *HTTPTrend `json:"api_trend,omitempty"`
}

type Sampling struct {
	Expected int      `json:"expected"`
	Observed int      `json:"observed"`
	Missing  []string `json:"missing,omitempty"`
}

type Coverage struct {
	Scope     Scope    `json:"scope"`
	Instances Sampling `json:"instances"`
	Gateways  Sampling `json:"gateways"`
}

type HTTPReader interface {
	Overview(context.Context, Scope) (Overview, error)
}

type ScrapeReader interface {
	Scrape(context.Context, Scope) (Coverage, error)
}
