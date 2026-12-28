package source_test

import (
	"context"
	"errors"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

func TestFixtureStatus(t *testing.T) {
	for _, tc := range []struct {
		app                   string
		port, gateways, ready int
		health                ops.ReadinessHealth
	}{
		{"shop", 15555, 2, 2, ops.HealthDegraded},
		{"blog", 25555, 1, 1, ops.HealthHealthy},
	} {
		t.Run(tc.app, func(t *testing.T) {
			target := ops.Target{Environment: "demo", App: tc.app}
			site, err := (source.Fixture{}).Load(t.Context(), target)
			if err != nil {
				t.Fatal(err)
			}
			if site.Application.ID != tc.app || site.Application.Services[0].Instances[0].Endpoints[0].Port != tc.port || len(site.Gateways) != tc.gateways {
				t.Fatalf("串站 %+v", site.Topology)
			}
			status, err := site.Status(t.Context(), "", "", false)
			if err != nil || status.Health != tc.health || status.Services["api"].Ready != tc.ready || status.Gateways.Observed != tc.gateways || status.Partial() {
				t.Fatalf("unexpected status %+v, %v", status, err)
			}
		})
	}
}

func TestPartialObservation(t *testing.T) {
	site, err := (source.Fixture{}).Load(t.Context(), ops.Target{Environment: "demo", App: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	delete(site.States["api"], "api-03")
	delete(site.RoutesOK, "gw-b")
	status, err := site.Status(t.Context(), "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	api := status.Services["api"]
	if !status.Partial() || status.Health != ops.HealthUnknown || api.Observed != 2 || api.NotReady != 1 || api.Unknown != 1 || api.UnknownIDs[0] != "api-03" || status.Gateways.Observed != 1 || status.Gateways.RoutesConsistent != nil {
		t.Fatalf("缺测被当成正常或故障 %+v", status)
	}
	// 已知容量不足时仍需同时保留网关缺测。
	site.States["api"]["api-03"] = ops.ReadinessNotReady
	status, err = site.Status(t.Context(), "", "", false)
	if err != nil || !status.Partial() || status.Health != ops.HealthUnhealthy {
		t.Fatalf("已知故障被缺测掩盖 %+v, %v", status, err)
	}
}

func TestFixtureScope(t *testing.T) {
	f := source.Fixture{}
	for _, target := range []ops.Target{{Environment: "prod", App: "shop"}, {Environment: "demo", App: "hidden"}} {
		if f.Allows(target) {
			t.Fatal("unexpected permission")
		}
		if _, err := f.Load(t.Context(), target); err == nil {
			t.Fatal("outside demo")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.Load(ctx, ops.Target{Environment: "demo", App: "shop"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel %v", err)
	}
}
