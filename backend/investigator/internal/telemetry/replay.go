package telemetry

import (
	"encoding/json/v2"
	"errors"
	"maps"
	"time"

	"go.opentelemetry.io/otel/trace"
)

const MaxSnapshotBytes = 1 << 20

var errTrace = errors.New("invalid classroom trace")

// Replay 只读本地快照。既不需要 Provider，也不重新执行工具或审批。
// 第 1 版课件固定了模拟单价。每份快照都保留当时的价目表，改价时应使用新的版本。
func Replay(data []byte) (View, error) {
	var v View
	if len(data) > MaxSnapshotBytes || json.Unmarshal(data, &v, json.RejectUnknownMembers(true)) != nil || v.Version != 1 || !maps.Equal(v.Rates, ClassroomRates()) || !v.validGraph() {
		return View{}, errTrace
	}
	totals, byModel := v.Totals, v.ByModel
	v.summarize()
	if v.Totals != totals || !maps.Equal(v.ByModel, byModel) {
		return View{}, errTrace
	}
	return v, nil
}

func (v View) validGraph() bool {
	if _, err := trace.TraceIDFromHex(v.TraceID); err != nil || len(v.Spans) == 0 || len(v.Spans) > 256 {
		return false
	}
	root := v.Spans[0]
	if root.Op != "investigate" || root.ParentID != "" || root.StartNS != 0 || root.DurationNS > int64(24*time.Hour) {
		return false
	}
	byID := map[string]Span{}
	for i, s := range v.Spans {
		if _, err := trace.SpanIDFromHex(s.ID); err != nil || byID[s.ID].ID != "" || !validOp(s.Op) || !validName(s.Op, s.Name) || !validOutcome(s.Outcome) {
			return false
		}
		if i != 0 && (s.ParentID == "" || s.Op == "investigate") {
			return false
		}
		if s.StartNS < 0 || s.DurationNS < 0 || s.StartNS > root.DurationNS-s.DurationNS {
			return false
		}
		if s.Hop != "" && (!hopID.MatchString(s.Hop) || s.Op != "plan" && s.Op != "specialist") {
			return false
		}
		if s.Op != "model" && (s.Retry || s.Usage != nil) {
			return false
		}
		if s.Usage != nil && !s.Usage.valid() {
			return false
		}
		byID[s.ID] = s
	}
	for _, s := range v.Spans[1:] {
		if s.LinkedPlan != "" || s.Op == "specialist" && s.Hop != "" {
			target := byID[s.LinkedPlan]
			if s.Op != "specialist" || target.Op != "plan" || target.Hop == "" || target.Hop != s.Hop || target.StartNS+target.DurationNS > s.StartNS {
				return false
			}
		}
		// 并行任务结束顺序不定。逐级走到唯一根节点，拒绝环与悬空引用。
		for depth := 0; s.ID != root.ID; depth++ {
			p, ok := byID[s.ParentID]
			if !ok || depth >= len(byID) || s.StartNS < p.StartNS || s.StartNS+s.DurationNS > p.StartNS+p.DurationNS {
				return false
			}
			s = p
		}
	}
	return true
}

func (u Usage) valid() bool {
	return u.Total >= 0 && u.Total <= 1_000_000_000 && u.Input >= 0 && u.Output >= 0 &&
		(u.Input == 0 && u.Output == 0 || u.Input <= u.Total && u.Output == u.Total-u.Input)
}
