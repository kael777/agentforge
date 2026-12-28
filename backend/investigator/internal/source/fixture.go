package source

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/inventory"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

//go:embed demo/shop.json
var shop []byte

//go:embed demo/blog.json
var blog []byte

// Topology 只描述一个应用的期望部署，不包含观测或其他站点。
type Topology struct {
	Revision    int                   `json:"revision"`
	Domain      string                `json:"domain"`
	Gateways    []string              `json:"gateways"`
	Routes      []Route               `json:"routes"`
	Application inventory.Application `json:"application"`
}

type Route struct {
	Exact   string `json:"exact,omitempty"`
	Prefix  string `json:"prefix,omitempty"`
	Service string `json:"service,omitempty"`
	Static  string `json:"static,omitempty"`
}

type Site struct {
	Topology
	ObservedAt time.Time                                `json:"observed_at"`
	States     map[string]map[string]ops.ReadinessState `json:"states"`
	RoutesOK   map[string]bool                          `json:"routes_ok"`
}

// Fixture 的白名单与文件名无关，用户输入不会参与路径拼接。
type Fixture struct{}

func (Fixture) Allows(t ops.Target) bool {
	return t.Environment == "demo" && (t.App == "shop" || t.App == "blog")
}

func (f Fixture) Load(ctx context.Context, t ops.Target) (Site, error) {
	if err := ctx.Err(); err != nil {
		return Site{}, err
	}
	if !f.Allows(t) {
		return Site{}, errors.New("target unavailable")
	}
	data := shop
	if t.App == "blog" {
		data = blog
	}
	var s Site
	if err := json.Unmarshal(data, &s); err != nil {
		return Site{}, err
	}
	if s.Application.ID != t.App || s.ObservedAt.IsZero() {
		return Site{}, errors.New("invalid fixture")
	}
	if err := s.Application.Validate(); err != nil {
		return Site{}, err
	}
	return s, nil
}
