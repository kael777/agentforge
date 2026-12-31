package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/memory"
)

func TestLessonCommands(t *testing.T) {
	var buf bytes.Buffer
	if err := run(t.Context(), &buf, []string{"-query", "网关 ECONNRESET"}); err != nil || !strings.Contains(buf.String(), "nginx-reset") || !strings.Contains(buf.String(), "RRF") {
		t.Fatal(err, buf.String())
	}
	buf.Reset()
	if err := run(t.Context(), &buf, []string{"-challenge", "-json"}); err != nil || !json.Valid(buf.Bytes()) {
		t.Fatal(err)
	}
	var challenge results
	if err := json.Unmarshal(buf.Bytes(), &challenge); err != nil || len(challenge.Methods) != 6 || len(challenge.Methods[0].Rows) != 10 {
		t.Fatal("独立问题集未运行", err)
	}
	buf.Reset()
	if err := run(t.Context(), &buf, []string{"-graph", "-json"}); err != nil {
		t.Fatal(err)
	}
	var report graphReport
	if err := json.Unmarshal(buf.Bytes(), &report); err != nil || len(report.Searches) != 3 {
		t.Fatal(err)
	}
	narrow, wide := report.Searches[0], report.Searches[2]
	if wide.Recall < 0.90 || wide.Recall > 1 || narrow.Comparisons >= wide.Comparisons || narrow.Comparisons >= float64(report.Documents) {
		t.Fatal(report)
	}
}

func TestScoring(t *testing.T) {
	// 一条命中第 2 位，一条完全没命中。无答案单独算，其中一半返回了干扰项。
	rows := []trial{
		{Want: []string{"a", "b"}, Found: []string{"x", "a", "z"}},
		{Want: []string{"c"}, Found: []string{}},
		{Want: []string{}, Found: []string{}},
		{Want: []string{}, Found: []string{"x"}},
	}
	s := score(rows)
	if s.Positives != 2 || s.Negatives != 2 || s.Recall != 0.25 || math.Abs(s.Precision-1.0/6) > 1e-9 || s.MRR != 0.25 || s.Top1 != 0 || s.Abstain != 0.5 || s.HitPrecision != 0.25 {
		t.Fatal(s)
	}
}

func TestDatasetValidation(t *testing.T) {
	var d dataset
	if err := json.Unmarshal(fixture, &d); err != nil {
		t.Fatal(err)
	}
	if err := d.validate(); err != nil {
		t.Fatal(err)
	}
	d.Queries[0].Want = []string{"missing"}
	if err := d.validate(); err == nil {
		t.Fatal("标签指向不存在的资料")
	}
	d.Queries[0].Want = []string{d.Documents[0].ID, d.Documents[0].ID}
	if err := d.validate(); err == nil {
		t.Fatal("重复的标签")
	}
}

func TestOfflineEvaluation(t *testing.T) {
	report, err := evaluate(t.Context(), 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Methods) != 6 {
		t.Fatal(len(report.Methods))
	}
	for _, m := range report.Methods {
		if m.Stats.Positives < 20 || m.Stats.Negatives < 5 {
			t.Fatal(m.Mode, m.Stats)
		}
		// 固定合成回归集的底线。挑战集单独报告，不参与排序规则调参。
		if m.Mode == memory.Rerank && (m.Stats.Recall < 0.95 || m.Stats.MRR < 0.9 || m.Stats.Abstain < 0.8 || m.Stats.HitPrecision < 0.6) {
			t.Errorf("重排回归 %+v", m.Stats)
		}
		for _, row := range m.Rows {
			if len(row.Found) > 3 {
				t.Fatal(row)
			}
			if m.Mode == memory.Rerank && row.Query == "网关 ECONNRESET" && (len(row.Found) == 0 || row.Found[0] != "nginx-reset") {
				t.Fatal(row)
			}
			if m.Mode == memory.Rerank && row.Query == "出现 999 次 5xx" && len(row.Found) != 0 {
				t.Fatal(row)
			}
			if m.Mode == memory.BM25 && row.Query == "ECONNRESET" && !slices.Contains(row.Found, "worker-reset") {
				t.Fatal(row)
			}
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := evaluate(ctx, 1, false); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
