package diagnostics_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/diagnostics"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
	"github.com/kael777/agentforge/backend/investigator/internal/tools"
)

type counter struct {
	source.Metrics
	reads int
}

func (r *counter) Overview(ctx context.Context, s ops.Scope) (ops.Overview, error) {
	r.reads++
	return r.Metrics.Overview(ctx, s)
}

func TestScopeBoundBeforeQuery(t *testing.T) {
	ctx := t.Context()
	r := &counter{Metrics: source.Metrics{Sites: source.Fixture{}}}
	scope, err := r.Bind(ctx, ops.Target{Environment: "demo", App: "shop"}, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if scope.Target != "demo/shop" || scope.Service != "api" || len(scope.InstanceIDs) != 3 || len(scope.GatewayIDs) != 2 || scope.Revision != 7 || scope.EndUTC.Sub(scope.StartUTC) != 15*time.Minute {
		t.Fatalf("wrong scope %+v", scope)
	}
	reg, err := tools.NewRegistry(diagnostics.HTTPOverview(scope, r), diagnostics.ScrapeStatus(scope, r))
	if err != nil {
		t.Fatal(err)
	}
	scope.InstanceIDs[0] = "changed"
	for _, args := range []string{`{"app":"blog"}`, `{"app":"shop","app":"blog"}`, `{"window":"1h"}`, `{"status_class":"all"}`, `{"url":"http://example.test"}`, "null", "[]", "{}{}", ""} {
		_, err := reg.Execute(ctx, agent.ToolCall{ID: "c1", Name: "http_overview", Arguments: json.RawMessage(args)})
		if err == nil || r.reads != 0 {
			t.Fatalf("should reject before reading %q", args)
		}
	}
	if _, err := reg.Execute(ctx, agent.ToolCall{ID: "c1", Name: "read_file", Arguments: json.RawMessage("{}")}); err == nil || r.reads != 0 {
		t.Fatal("unknown tool read data")
	}
	result, err := reg.Execute(ctx, agent.ToolCall{ID: "c1", Name: "http_overview", Arguments: json.RawMessage(" { } ")})
	if err != nil || r.reads != 1 {
		t.Fatalf("read %d times, %v", r.reads, err)
	}
	var got ops.Overview
	if err := json.Unmarshal([]byte(result.Content), &got); err != nil || got.Scope.InstanceIDs[0] != "api-01" || got.API.Requests != 200 || got.API.Errors5xx != 5 || got.Gateways.Errors5xx != 5 {
		t.Fatalf("%s %v", result.Content, err)
	}
	scrape, err := reg.Execute(ctx, agent.ToolCall{ID: "c2", Name: "scrape_status", Arguments: json.RawMessage("{}")})
	var coverage ops.Coverage
	if err != nil || json.Unmarshal([]byte(scrape.Content), &coverage) != nil || coverage.Instances.Observed != 3 || coverage.Gateways.Observed != 2 || r.reads != 1 {
		t.Fatalf("scrape %s %v", scrape.Content, err)
	}
}

type sites struct {
	source.Fixture
	revoked, changed bool
	loads            int
}

func (s *sites) Allows(t ops.Target) bool { return !s.revoked && s.Fixture.Allows(t) }
func (s *sites) Load(ctx context.Context, t ops.Target) (source.Site, error) {
	s.loads++
	site, err := s.Fixture.Load(ctx, t)
	if s.changed {
		site.Revision++
	}
	return site, err
}

func TestScopeRecheckedBeforeRead(t *testing.T) {
	ctx := t.Context()
	sites := &sites{}
	reader := source.Metrics{Sites: sites}
	if _, err := reader.Bind(ctx, ops.Target{Environment: "prod", App: "shop"}, 15*time.Minute); err == nil || sites.loads != 0 {
		t.Fatal("denied target was loaded")
	}
	scope, err := reader.Bind(ctx, ops.Target{Environment: "demo", App: "shop"}, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	tool := diagnostics.HTTPOverview(scope, reader)
	sites.revoked = true
	if _, err := tool.Execute(ctx, json.RawMessage("{}")); err == nil || sites.loads != 1 {
		t.Fatal("revoked access")
	}
	sites.revoked = false
	sites.changed = true
	if _, err := tool.Execute(ctx, json.RawMessage("{}")); err == nil {
		t.Fatal("mixed inventory revisions")
	}
	sites.changed = false
	scope.InstanceIDs = scope.InstanceIDs[:1]
	if _, err := reader.Overview(ctx, scope); err == nil {
		t.Fatal("silently expanded selection")
	}
}
