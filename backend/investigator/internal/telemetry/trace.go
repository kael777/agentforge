// Package telemetry 使用独立的 OpenTelemetry SDK，每次调查拥有自己的本地导出器。
package telemetry

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/resource"
	sdk "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

type Span struct {
	ID         string `json:"span_id"`
	ParentID   string `json:"parent_id,omitempty"`
	Op         string `json:"operation"`
	Name       string `json:"name,omitempty"`
	Hop        string `json:"hop,omitempty"`
	LinkedPlan string `json:"linked_plan,omitempty"`
	StartNS    int64  `json:"start_ns"`
	DurationNS int64  `json:"duration_ns"`
	Outcome    string `json:"outcome"`
	Usage      *Usage `json:"usage,omitempty"`
	Retry      bool   `json:"retry,omitempty"`
}

type View struct {
	Version int               `json:"schema_version"`
	TraceID string            `json:"trace_id"`
	Spans   []Span            `json:"spans"`
	Rates   map[string]Rate   `json:"classroom_rates"`
	ByModel map[string]Totals `json:"by_model"`
	Totals  Totals            `json:"totals"`
}

type key struct{}
type Run struct {
	provider *sdk.TracerProvider
	tracer   trace.Tracer
	root     *Segment
	sink     *localExporter
	plans    sync.Map // 当前调查的 C001 等规划编号 → 规划 SpanContext
}

// Begin 只影响传入的上下文。不会改全局 Provider，也不会把已有外部 trace 当成本次根。
func Begin(ctx context.Context) (context.Context, *Run) {
	sink := &localExporter{start: time.Now()}
	provider := sdk.NewTracerProvider(sdk.WithResource(resource.Empty()), sdk.WithSampler(sdk.AlwaysSample()), sdk.WithSyncer(sink))
	r := &Run{provider: provider, tracer: provider.Tracer("agentforge/lesson5"), sink: sink}
	ctx = context.WithValue(ctx, key{}, r)
	ctx, root := r.tracer.Start(ctx, "investigate", trace.WithNewRoot(), trace.WithTimestamp(sink.start))
	r.root = &Segment{root}
	return ctx, r
}

func ID(ctx context.Context) string {
	if r, _ := ctx.Value(key{}).(*Run); r != nil {
		return r.root.SpanContext().TraceID().String()
	}
	return ""
}

// Finish 在子任务已全部结束后调用。同步导出使返回值覆盖本次调查的全部已结束 Span。
func (r *Run) Finish(outcome string) View {
	r.root.End(outcome)
	_ = r.provider.Shutdown(context.Background())
	r.sink.mu.Lock()
	rows := slices.Clone(r.sink.rows)
	r.sink.mu.Unlock()
	// 根节点在前，其余按启动时间排列。时间相同时用 ID 建树。
	slices.SortStableFunc(rows, func(a, b Span) int {
		if a.Op != b.Op && a.Op == "investigate" {
			return -1
		}
		if a.Op != b.Op && b.Op == "investigate" {
			return 1
		}
		return cmp.Compare(a.StartNS, b.StartNS)
	})
	v := View{Version: 1, TraceID: r.root.SpanContext().TraceID().String(), Spans: rows, Rates: ClassroomRates()}
	v.summarize()
	return v
}

type Segment struct{ trace.Span }

func (s *Segment) End(outcome string) {
	if s == nil {
		return
	}
	if !validOutcome(outcome) {
		outcome = "error"
	}
	s.SetAttributes(attribute.String("af.outcome", outcome))
	switch outcome {
	case "ok", "stop", "plan", "delegate", "completed", "dry_run_only":
		s.SetStatus(codes.Ok, "")
	default:
		s.SetStatus(codes.Error, outcome)
	}
	s.Span.End()
}

var hopID = regexp.MustCompile("^C[0-9]{3}$")

func Start(ctx context.Context, op, name string) (context.Context, *Segment) {
	return start(ctx, op, name, "")
}

func Plan(ctx context.Context, role, hop string) (context.Context, *Segment) {
	return start(ctx, "plan", role, hop)
}

// Expert 的父节点是实际调度者。用 Span Link 关联更早结束的规划，不伪造串行父子关系。
func Expert(ctx context.Context, role, hop string) (context.Context, *Segment) {
	return start(ctx, "specialist", role, hop)
}

func start(ctx context.Context, op, name, hop string) (context.Context, *Segment) {
	r, _ := ctx.Value(key{}).(*Run)
	if r == nil {
		return ctx, nil
	}
	if !validOp(op) || op == "investigate" {
		op = "other"
	}
	if !validName(op, name) {
		name = "other"
	}
	options := []trace.SpanStartOption{trace.WithAttributes(attribute.String("af.name", name))}
	if op == "model" {
		options = append(options, trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(attribute.String("gen_ai.request.model", name)))
	}
	if hopID.MatchString(hop) {
		options = append(options, trace.WithAttributes(attribute.String("af.hop", hop)))
		if op == "specialist" {
			if plan, ok := r.plans.Load(hop); ok {
				options = append(options, trace.WithLinks(trace.Link{SpanContext: plan.(trace.SpanContext)}))
			}
		}
	}
	ctx, span := r.tracer.Start(ctx, op, options...)
	if op == "plan" && hopID.MatchString(hop) {
		r.plans.Store(hop, span.SpanContext())
	}
	return ctx, &Segment{span}
}

type localExporter struct {
	start time.Time
	mu    sync.Mutex
	rows  []Span
}

func (e *localExporter) Shutdown(context.Context) error { return nil }

// 导出层只提取固定字段，不复制 SDK 资源、任意属性、Baggage、事件或异常正文。
func (e *localExporter) ExportSpans(_ context.Context, spans []sdk.ReadOnlySpan) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, raw := range spans {
		if raw.InstrumentationScope().Name != "agentforge/lesson5" {
			continue
		}
		s := Span{ID: raw.SpanContext().SpanID().String(), Op: raw.Name(), StartNS: raw.StartTime().Sub(e.start).Nanoseconds(), DurationNS: raw.EndTime().Sub(raw.StartTime()).Nanoseconds()}
		if raw.Parent().IsValid() {
			s.ParentID = raw.Parent().SpanID().String()
		}
		if links := raw.Links(); len(links) > 0 {
			s.LinkedPlan = links[0].SpanContext.SpanID().String()
		}
		var total, input, output int64 = -1, 0, 0
		for _, a := range raw.Attributes() {
			switch a.Key {
			case "af.name":
				s.Name = a.Value.AsString()
			case "af.hop":
				s.Hop = a.Value.AsString()
			case "af.outcome":
				s.Outcome = a.Value.AsString()
			case "af.retry":
				s.Retry = a.Value.AsBool()
			case "af.total_tokens":
				total = a.Value.AsInt64()
			case "gen_ai.usage.input_tokens":
				input = a.Value.AsInt64()
			case "gen_ai.usage.output_tokens":
				output = a.Value.AsInt64()
			}
		}
		// SDK 允许其他库改写当前 Span，导出时再检查一次标签。
		if !validOp(s.Op) {
			s.Op = "other"
		}
		if !validName(s.Op, s.Name) {
			s.Name = "other"
		}
		if !validOutcome(s.Outcome) {
			s.Outcome = "error"
		}
		if !hopID.MatchString(s.Hop) || s.Op != "plan" && s.Op != "specialist" {
			s.Hop = ""
		}
		if s.Op != "specialist" {
			s.LinkedPlan = ""
		}
		if s.Op != "model" {
			s.Retry = false
		}
		if u := (Usage{total, input, output}); s.Op == "model" && u.valid() {
			s.Usage = &u
		}
		e.rows = append(e.rows, s)
	}
	return nil
}
