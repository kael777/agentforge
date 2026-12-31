package telemetry_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"go.opentelemetry.io/otel/codes"
	sdk "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
	"github.com/kael777/agentforge/backend/investigator/internal/telemetry"
)

func usage(in, out int) agent.CompletionResponse {
	return agent.CompletionResponse{Message: agent.Message{Role: agent.RoleAssistant, Content: "PRIVATE output"}, FinishReason: agent.FinishReasonStop,
		UsageKnown: true, Usage: agent.TokenUsage{InputTokens: in, OutputTokens: out, TotalTokens: in + out}}
}

func TestRetryChargesEveryReportedAttemptOnce(t *testing.T) {
	ctx, r := telemetry.Begin(t.Context())
	root := trace.SpanContextFromContext(ctx)
	if !root.IsValid() || !root.IsSampled() {
		t.Fatal("no active OTel span")
	}
	ctx, parent := telemetry.Start(ctx, "specialist", "database")
	model := fake.New(fake.ScriptedResult{Response: usage(400, 100), Err: context.DeadlineExceeded}, fake.Reply(usage(800, 200)))
	req := agent.CompletionRequest{Model: "lab-fast", Messages: []agent.Message{{Content: "PRIVATE raw prompt"}}}
	if _, err := telemetry.Complete(ctx, model, req, false); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if _, err := telemetry.Complete(ctx, model, req, true); err != nil {
		t.Fatal(err)
	}
	parent.End("ok")
	result := r.Finish("stop")
	b := result.Totals
	if root.TraceID().String() != result.TraceID || len(result.Spans) != 4 || b.Attempts != 2 || b.Retries != 1 || b.Failures != 1 || b.Input != 1200 || b.Output != 300 || b.Tokens != 1500 || b.MicroUSD != 2100 || !b.Complete {
		t.Fatal(result)
	}
	if result.ByModel["lab-fast"] != b {
		t.Fatal(result.ByModel)
	}
	raw, _ := json.Marshal(result)
	if strings.Contains(string(raw), "PRIVATE") {
		t.Fatal("leaked content")
	}
}

func TestUnknownUsageIsNotFree(t *testing.T) {
	ctx, r := telemetry.Begin(t.Context())
	malformed := usage(-2, 3)
	inconsistent := usage(3, 4)
	inconsistent.Usage.TotalTokens = 99
	provider := fake.New(fake.Reply(usage(80, 20)), fake.Fail(errors.New("PRIVATE credential")), fake.Reply(malformed), fake.Reply(inconsistent), fake.Reply(usage(5, 7)))
	for _, m := range []string{"lab-reasoning", "lab-fast", "lab-fast", "lab-fast", "PRIVATE deployment"} {
		telemetry.Complete(ctx, provider, agent.CompletionRequest{Model: m}, false)
	}
	result := r.Finish("PRIVATE error")
	b := result.Totals
	if b.Attempts != 5 || b.MissingUsage != 3 || b.Unpriced != 1 || b.Tokens != 112 || b.MicroUSD != 560 || b.Complete || b.Failures != 1 {
		t.Fatal(b)
	}
	raw, _ := json.Marshal(result)
	if strings.Contains(string(raw), "PRIVATE") {
		t.Fatal("unsafe attributes")
	}
}

func TestTraceIsolation(t *testing.T) {
	var wg sync.WaitGroup
	var ids sync.Map
	for range 8 {
		wg.Go(func() {
			ctx, r := telemetry.Begin(t.Context())
			var batch sync.WaitGroup
			for range 4 {
				batch.Go(func() {
					c, worker := telemetry.Start(ctx, "specialist", "monitor")
					_, tool := telemetry.Start(c, "tool", "scrape_status")
					tool.End("ok")
					worker.End("ok")
				})
			}
			batch.Wait()
			view := r.Finish("stop")
			if _, used := ids.LoadOrStore(view.TraceID, true); used || len(view.Spans) != 9 || view.Totals.Attempts != 0 {
				t.Error(view)
			}
			workers := map[string]bool{}
			for _, s := range view.Spans {
				if s.Op == "specialist" {
					workers[s.ID] = true
				}
			}
			for _, s := range view.Spans {
				if s.Op == "tool" && !workers[s.ParentID] {
					t.Error(s)
				}
			}
		})
	}
	wg.Wait()
}
func TestTotalOnlyPreservesTokensWithoutInventingSplit(t *testing.T) {
	ctx, r := telemetry.Begin(t.Context())
	answer := usage(0, 0)
	answer.Usage.TotalTokens = 15
	telemetry.Complete(ctx, fake.New(fake.Reply(answer)), agent.CompletionRequest{Model: "lab-fast"}, false)
	b := r.Finish("stop").Totals
	if b.Tokens != 15 || b.Input != 0 || b.Output != 0 || b.Complete || b.Unpriced != 1 || b.MissingUsage != 0 {
		t.Fatal(b)
	}
}
func TestDryRunHasSuccessfulOTelStatus(t *testing.T) {
	ctx, r := telemetry.Begin(t.Context())
	_, span := telemetry.Start(ctx, "approval", "")
	span.End("dry_run_only")
	r.Finish("stop")
	if got := span.Span.(sdk.ReadOnlySpan).Status().Code; got != codes.Ok {
		t.Fatal(got)
	}
}
