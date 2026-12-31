package evals

import (
	"context"
	"errors"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
)

func TestSuiteUsesMicroAveragesAndFreshRuns(t *testing.T) {
	d, _ := Load()
	got, err := d.Evaluate(t.Context(), Options{Runtime: Direct, Repeat: 2, Demo: "omit", Judge: &Judge{Model: "demo", Provider: DemoJudge{}}})
	if err != nil {
		t.Fatal(err)
	}
	// 每轮必答项 17 条，logs-down 的连接池观察是选答，pool 的假设是必答。
	s := got.Summary
	if s.Tasks != (Ratio{30, 32}) || s.Reports != (Ratio{18, 20}) || s.Rejections != (Ratio{12, 12}) ||
		s.Precision != (Ratio{32, 32}) || s.Coverage != (Ratio{32, 34}) || s.Judged != (Ratio{20, 20}) || s.MissingUsage != 2 {
		t.Fatal(s)
	}
	ids := map[string]bool{}
	for _, row := range got.Rows {
		if row.TraceID == "" || ids[row.TraceID] {
			t.Fatal("state reused")
		}
		ids[row.TraceID] = true
		if row.Case == "counter" && (row.Passed || *row.Opinion.Clarity != 2 || row.Models != 4 || row.Tools != 5 || row.MicroUSD != 2880) {
			t.Fatal(row)
		}
		if row.Case == "forged" && row.Opinion.Status != "skipped" {
			t.Fatal(row)
		}
	}
}

func TestSuiteAbstentionAndCancellation(t *testing.T) {
	d, _ := Load()
	j := &Judge{Provider: fake.New(fake.Fail(errors.New("offline"))), Model: "test"}
	got, err := d.Evaluate(t.Context(), Options{Runtime: ADK, Case: "pool", Repeat: 1, Judge: j})
	if err != nil || got.Summary.Judged != (Ratio{0, 1}) || !got.Rows[0].Passed || got.Rows[0].Opinion.Clarity != nil {
		t.Fatal(got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := d.Evaluate(ctx, Options{Runtime: ADK, Repeat: 1}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestSuiteRejectsInvalidOptions(t *testing.T) {
	d, _ := Load()
	for _, o := range []Options{
		{Runtime: ADK, Repeat: 0}, {Runtime: ADK, Repeat: 11}, {Runtime: "bad", Repeat: 1}, {Runtime: Direct, Case: "other", Repeat: 1},
		{Runtime: Direct, Case: "gap", Demo: "omit", Repeat: 1}, {Runtime: Direct, Demo: "pass", Repeat: 1},
	} {
		if _, err := d.Evaluate(t.Context(), o); err == nil {
			t.Error(o)
		}
	}
}
