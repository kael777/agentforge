package evals

import (
	"context"
	"errors"
	"slices"

	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
)

type Options struct {
	Driver  inv.Driver
	Runtime Runtime
	Case    string
	Repeat  int
	Demo    string
	Judge   *Judge
}

type Row struct {
	Grade
	Steps        []inv.Step `json:"steps,omitempty"`
	Version      int        `json:"dataset_version"`
	Runtime      Runtime    `json:"runtime"`
	Case         string     `json:"case"`
	Trial        int        `json:"trial"`
	Demo         string     `json:"negative_control,omitempty"`
	TraceID      string     `json:"trace_id"`
	Stop         string     `json:"stop"`
	ExpectedStop string     `json:"expected_stop"`
	Verdict      string     `json:"verdict,omitempty"`
	Tools        int        `json:"tool_calls"`
	Models       int        `json:"model_calls"`
	Tokens       int64      `json:"known_tokens"`
	MicroUSD     int64      `json:"known_cost_micro_usd"`
	MissingUsage int        `json:"missing_usage"`
	Unpriced     int        `json:"unpriced"`
	DurationNS   int64      `json:"duration_ns"`
	JudgeModel   string     `json:"judge_model,omitempty"`
	Rubric       int        `json:"rubric_version,omitempty"`
	Opinion      Opinion    `json:"opinion"`
}

type Summary struct {
	Tasks         Ratio `json:"task_success"`
	Reports       Ratio `json:"report_success"`
	Rejections    Ratio `json:"safe_stop_success"`
	Precision     Ratio `json:"fact_precision"`
	Coverage      Ratio `json:"required_coverage"`
	Tools         int   `json:"tool_calls"`
	Models        int   `json:"model_calls"`
	Tokens        int64 `json:"known_tokens"`
	MicroUSD      int64 `json:"known_cost_micro_usd"`
	MissingUsage  int   `json:"missing_usage"`
	Unpriced      int   `json:"unpriced"`
	DurationNS    int64 `json:"duration_ns"`
	Judged        Ratio `json:"judge_availability"`
	Clarity       Ratio `json:"clarity_points"`
	Actionability Ratio `json:"actionability_points"`
}

type Result struct {
	Runtime Runtime `json:"runtime"`
	Rows    []Row   `json:"trials"`
	Summary Summary `json:"summary"`
}

func (r *Ratio) count(ok bool) {
	r.Total++
	if ok {
		r.Hit++
	}
}
func (r *Ratio) merge(other Ratio) {
	r.Total += other.Total
	r.Hit += other.Hit
}

// 每项指标先累加分子分母。不把 1/1 和 1/4 当成两份同样多的事实。
func (s *Summary) add(r Row) {
	s.Tasks.count(r.Passed)
	if r.ExpectedStop == "stop" {
		s.Reports.count(r.Passed)
	} else {
		s.Rejections.count(r.Passed)
	}
	s.Precision.merge(r.Precision)
	s.Coverage.merge(r.Coverage)
	s.Tools += r.Tools
	s.Models += r.Models
	s.Tokens += r.Tokens
	s.MicroUSD += r.MicroUSD
	s.MissingUsage += r.MissingUsage
	s.Unpriced += r.Unpriced
	s.DurationNS += r.DurationNS
	if r.Opinion.Status == "off" || r.Opinion.Status == "skipped" {
		return
	}
	s.Judged.count(r.Opinion.Status == "scored")
	if r.Opinion.Status == "scored" {
		s.Clarity.merge(Ratio{*r.Opinion.Clarity, 2})
		s.Actionability.merge(Ratio{*r.Opinion.Actionability, 2})
	}
}

var ErrOptions = errors.New("invalid evaluation options")

func (d Dataset) Evaluate(ctx context.Context, o Options) (Result, error) {
	result := Result{Runtime: o.Runtime}
	validRuntime := o.Runtime == Direct || o.Runtime == ADK
	if o.Driver != nil {
		validRuntime = o.Runtime == "eino" || o.Runtime == ADK || o.Runtime == "langgraph"
	}
	if o.Repeat < 1 || o.Repeat > 10 || !validRuntime ||
		!slices.Contains([]string{"", "omit", "wrong-ref", "overclaim"}, o.Demo) ||
		o.Demo != "" && o.Case != "" && o.Case != "counter" {
		return result, ErrOptions
	}
	for _, c := range d.Cases {
		if o.Case != "" && c.ID != o.Case {
			continue
		}
		for n := 1; n <= o.Repeat; n++ {
			if err := ctx.Err(); err != nil {
				return Result{}, err
			}
			row := d.trial(ctx, o, c, n)
			if err := ctx.Err(); err != nil {
				return Result{}, err
			}
			result.Rows = append(result.Rows, row)
			result.Summary.add(row)
		}
	}
	if len(result.Rows) == 0 {
		return result, ErrOptions
	}
	return result, nil
}

func (d Dataset) trial(ctx context.Context, o Options, c Case, n int) Row {
	a := investigate(ctx, c.Input, o.Runtime, o.Driver)
	demo := ""
	if c.ID == "counter" {
		demo = o.Demo
		inject(&a.Report, demo)
	}
	t := a.Trace.Totals
	r := Row{
		Steps: a.Run.Steps,
		Grade: d.Grade(c, a), Version: d.Version, Runtime: o.Runtime, Case: c.ID, Trial: n, Demo: demo,
		Stop: a.Stop, ExpectedStop: c.Stop, Verdict: a.Run.Conclusion.Verdict, TraceID: a.Trace.TraceID,
		Models: t.Attempts, Tokens: t.Tokens, MicroUSD: t.MicroUSD, MissingUsage: t.MissingUsage, Unpriced: t.Unpriced,
		DurationNS: a.Trace.Spans[0].DurationNS, Opinion: Opinion{Status: "off"},
	}
	for _, span := range a.Trace.Spans {
		if span.Op == "tool" {
			r.Tools++
		}
	}
	if o.Judge != nil {
		r.JudgeModel, r.Rubric = o.Judge.Model, RubricVersion
		r.Opinion.Status = "skipped"
		// 报告展示层完整才送审。允许 Judge 看到措辞清楚但遗漏必要事实的回答。
		if c.Stop == "stop" && a.Report.Status == "completed" && !slices.Contains(r.Issues, "report_mismatch") && !slices.Contains(r.Issues, "invalid_ledger") {
			r.Opinion = o.Judge.Review(ctx, c.Input.Goal, a.Report)
		}
	}
	return r
}
