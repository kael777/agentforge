package diagnostics_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/diagnostics"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

type counted struct {
	source.Incident
	reads int
}

func (c *counted) Signals(ctx context.Context, s ops.Scope, kind string, limit int) (ops.Signals, error) {
	c.reads++
	return c.Incident.Signals(ctx, s, kind, limit)
}
func TestIncidentArguments(t *testing.T) {
	ctx := t.Context()
	r := &counted{Incident: source.DemoIncident("pool")}
	target, _ := ops.ParseTarget("demo/shop")
	s, err := r.Bind(ctx, target, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := diagnostics.IncidentTools(s, r)
	if err != nil || len(reg.Definitions()) != 6 {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		tool, args string
		ok         bool
	}{
		{"restart", "{}", false}, {"db_pool", `{"target":"demo/blog"}`, false},
		{"route_breakdown", `{"status_class":"404"}`, false},
		{"route_breakdown", `{"status_class":"5xx","url":"x"}`, false},
		{"route_breakdown", `{"status_class":"429"}`, true},
		{"error_signals", `{"kind":"other"}`, false},
		{"error_signals", `{"kind":"all","limit":11}`, false},
		{"error_signals", `{"kind":"timeout","limit":6}`, false},
		{"error_signals", `{"kind":"timeout","limit":null}`, false},
		{"error_signals", `{"kind":"all","limit":0}`, false},
		{"error_signals", `{"kind":"timeout","kind":"all"}`, false},
		{"error_signals", `{"kind":"all","Kind":"timeout"}`, false},
		{"error_signals", `{"kind":"timeout"}`, true},
		{"error_signals", `{"kind":"rate_limit","limit":10}`, true},
	} {
		result, err := reg.Execute(ctx, agent.ToolCall{ID: "call", Name: tc.tool, Arguments: json.RawMessage(tc.args)})
		if (err == nil) != tc.ok || strings.Contains(result.Content, "INJECT") {
			t.Errorf("%s %s %v", tc.tool, tc.args, err)
		}
	}
	if r.reads != 2 {
		t.Fatal("invalid args reached logs", r.reads)
	}
}

func TestIncidentScope(t *testing.T) {
	ctx := t.Context()
	r := source.DemoIncident("backup")
	target, _ := ops.ParseTarget("demo/shop")
	s, err := r.Bind(ctx, target, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	got, err := r.Backup(ctx, s)
	if err != nil || got.State != "stale" {
		t.Fatal(got, err)
	}
	s.Target = "demo/blog"
	if _, err := r.Backup(ctx, s); err == nil {
		t.Fatal("accepted wrong membership")
	}
	s.Target = "prod/shop"
	if _, err := r.Pool(ctx, s); err == nil {
		t.Fatal("production scope")
	}
}
