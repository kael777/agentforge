package telemetry_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
	"github.com/kael777/agentforge/backend/investigator/internal/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

func TestReplayValidatesGraphAndRecomputesCharges(t *testing.T) {
	ctx, r := telemetry.Begin(t.Context())
	ctx, parent := telemetry.Start(ctx, "supervisor", "")
	p, plan := telemetry.Plan(ctx, "database", "C001")
	telemetry.Complete(p, fake.New(fake.Reply(usage(11, 3))), agent.CompletionRequest{Model: "lab-fast"}, false)
	plan.End("plan")
	_, expert := telemetry.Expert(ctx, "database", "C001")
	expert.End("stop")
	parent.End("stop")
	view := r.Finish("stop")
	data, _ := json.Marshal(view)
	got, err := telemetry.Replay(data)
	if err != nil || !reflect.DeepEqual(view, got) {
		t.Fatal(err, got)
	}
	for _, mode := range []string{"id", "parent", "cycle", "link", "price", "total", "usage", "name", "root", "orphan", "negative"} {
		var broken telemetry.View
		json.Unmarshal(data, &broken)
		s := &broken.Spans[len(broken.Spans)-1]
		switch mode {
		case "id":
			s.ID = broken.Spans[0].ID
		case "parent":
			s.ParentID = "1234567890abcdef"
		case "cycle":
			s.ParentID = s.ID
		case "link":
			s.LinkedPlan = broken.Spans[0].ID
		case "price":
			broken.Rates["lab-fast"] = telemetry.Rate{}
		case "total":
			broken.Totals.MicroUSD++
		case "usage":
			s.Usage = &telemetry.Usage{Total: 5}
		case "name":
			s.Name = "PRIVATE"
		case "root":
			broken.Spans[0].ParentID = s.ID
		case "orphan":
			s.ParentID = ""
		case "negative":
			s.DurationNS = -1
		}
		raw, _ := json.Marshal(broken)
		if _, err := telemetry.Replay(raw); err == nil {
			t.Error(mode)
		}
	}
	for _, bad := range []string{string(data) + "{}", strings.Repeat(" ", 1<<20) + string(data), strings.Replace(string(data), "{", `{"trace_id":"PRIVATE",`, 1)} {
		if _, err := telemetry.Replay([]byte(bad)); err == nil {
			t.Fatal("unsafe snapshot accepted")
		}
	}
}

func TestExporterRejectsUnexpectedSpanMetadata(t *testing.T) {
	ctx, run := telemetry.Begin(t.Context())
	child, span := telemetry.Start(ctx, "tool", "db_pool")
	raw := trace.SpanFromContext(child)
	raw.SetName("PRIVATE from library")
	raw.SetAttributes(attribute.String("af.name", "PRIVATE alias"), attribute.String("af.hop", "PRIVATE hop"))
	raw.AddEvent("PRIVATE event")
	span.End("PRIVATE error")
	data, _ := json.Marshal(run.Finish("stop"))
	if strings.Contains(string(data), "PRIVATE") {
		t.Fatal("unfiltered span metadata")
	}
}
