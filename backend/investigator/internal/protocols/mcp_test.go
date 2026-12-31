package protocols_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/protocols"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

func fixture(t *testing.T, scene string) (source.Incident, ops.Target, ops.Scope) {
	t.Helper()
	src := source.DemoIncident(scene)
	target, _ := ops.ParseTarget("demo/shop")
	scope, err := src.Bind(t.Context(), target, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return src, target, scope
}

func connect(t *testing.T, src source.Incident, scope ops.Scope) *protocols.Tools {
	t.Helper()
	server, err := protocols.NewToolServer(scope, src)
	if err != nil {
		t.Fatal(err)
	}
	a, b := mcp.NewInMemoryTransports()
	ss, err := server.Connect(t.Context(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	client, err := protocols.OpenTools(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	return client
}

func TestDiscoverAndCall(t *testing.T) {
	src, _, scope := fixture(t, "counter")
	client := connect(t, src, scope)
	defs := client.Definitions()
	if len(defs) != 6 {
		t.Fatal(len(defs))
	}
	names := map[string]bool{}
	for _, d := range defs {
		if d.Description == "" || !json.Valid(d.InputSchema) {
			t.Fatal(d)
		}
		names[d.Name] = true
		if d.Name == "route_breakdown" && !strings.Contains(string(d.InputSchema), "status_class") {
			t.Fatal(d)
		}
	}
	for _, tc := range []struct {
		name, args, key string
		value           any
	}{
		{"scrape_status", "{}", "instances", nil},
		{"http_overview", "{}", "api", nil},
		{"db_pool", "{}", "waits", float64(2)},
		{"error_signals", `{"kind":"timeout","limit":5}`, "timeout", float64(3)},
		{"route_breakdown", `{"status_class":"5xx"}`, "errors", float64(5)},
		{"backup_freshness", "{}", "state", "fresh"},
	} {
		result, err := client.Execute(t.Context(), agent.ToolCall{ID: "original", Name: tc.name, Arguments: json.RawMessage(tc.args)})
		if !names[tc.name] || err != nil || result.IsError || result.Name != tc.name || result.ToolCallID != "original" {
			t.Fatal(tc.name, result, err)
		}
		var data map[string]any
		if json.Unmarshal([]byte(result.Content), &data) != nil || data[tc.key] == nil || tc.value != nil && data[tc.key] != tc.value || strings.Contains(result.Content, "INJECT") {
			t.Fatal(tc.name, result)
		}
	}
}

type recordingReader struct {
	source.Incident
	reads int
}

func (r *recordingReader) Signals(ctx context.Context, s ops.Scope, kind string, n int) (ops.Signals, error) {
	r.reads++
	return r.Incident.Signals(ctx, s, kind, n)
}
func TestToolServerRejectsInvalidInputBeforeRead(t *testing.T) {
	src, _, scope := fixture(t, "pool")
	r := &recordingReader{Incident: src}
	server, err := protocols.NewToolServer(scope, r)
	if err != nil {
		t.Fatal(err)
	}
	a, b := mcp.NewInMemoryTransports()
	ss, err := server.Connect(t.Context(), a, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "tester", Version: "1.0.0"}, nil).Connect(t.Context(), b, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	for _, tc := range []struct{ name, args string }{
		{"restart", "{}"}, {"http_overview", `{"target":"demo/blog"}`}, {"error_signals", `{"kind":"timeout","limit":6}`},
		{"error_signals", `{"kind":"timeout","kind":"all"}`}, {"error_signals", `{"kind":"all","target":"prod/shop"}`},
	} {
		result, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.name, Arguments: json.RawMessage(tc.args)})
		if err == nil && (!result.IsError || result.StructuredContent != nil) {
			t.Errorf("accepted %s %s %+v", tc.name, tc.args, result)
		}
	}
	if r.reads != 0 {
		t.Fatal("unauthorized reads", r.reads)
	}
}
