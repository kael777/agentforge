package adkrun

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"
)

// Summary 只包含已压缩的前缀。Through 是已覆盖的最大成功问次，允许中间有空号。
type Summary struct {
	Through    int                     `json:"through"`
	Facts      []HistoricalObservation `json:"facts,omitempty"`
	Hypotheses []Hypothesis            `json:"hypotheses,omitempty"`
}

type Hypothesis struct {
	Turn int    `json:"turn"`
	Text string `json:"text"`
}

// SummaryTurn 已按任务隔离、脱敏并从原始工具记录中提取指标。
type SummaryTurn struct {
	Turn     int                     `json:"turn"`
	Question string                  `json:"question"`
	Answer   string                  `json:"answer"`
	Facts    []HistoricalObservation `json:"facts,omitempty"`
}

// Summarizer 负责选择要保留的内容。进度和事实校验由宿主控制。
type Summarizer interface {
	Summarize(ctx context.Context, previous Summary, delta []SummaryTurn) (Summary, error)
}

const (
	maxFacts        = 4
	maxHypotheses   = 3
	maxSummaryBatch = 4
)

var ErrInvalidSummary = errors.New("摘要包含无法核验的记录")

// 课堂只收录明确标为假设的原句。模型猜测不能产生新的观测。
func (t SummaryTurn) hypothesis() (Hypothesis, bool) {
	for _, raw := range []string{t.Question, t.Answer} {
		for _, prefix := range []string{"假设：", "假设:"} {
			if text, ok := strings.CutPrefix(strings.TrimSpace(raw), prefix); ok {
				text = strings.TrimSpace(text)
				if text != "" && utf8.RuneCountInString(text) <= 120 && !secretMarker.MatchString(text) {
					return Hypothesis{Turn: t.Turn, Text: text}, true
				}
			}
		}
	}
	return Hypothesis{}, false
}

// 合并之前已经核验的摘要和新来源，产生这一批可以选择的全部条目。
func candidates(previous Summary, delta []SummaryTurn) (Summary, error) {
	out := Summary{Through: previous.Through, Facts: slices.Clone(previous.Facts), Hypotheses: slices.Clone(previous.Hypotheses)}
	for _, t := range delta {
		if t.Turn <= out.Through {
			return Summary{}, ErrInvalidSummary
		}
		out.Through = t.Turn
		for _, fact := range t.Facts {
			if fact.Turn != t.Turn || fact.EvidenceID == "" || fact.Tool == "" || !fact.EndUTC.After(fact.StartUTC) {
				return Summary{}, ErrInvalidSummary
			}
			out.Facts = append(out.Facts, fact)
		}
		if h, ok := t.hypothesis(); ok {
			out.Hypotheses = append(out.Hypotheses, h)
		}
	}
	return out, nil
}

// ExtractiveSummarizer 离线保留最近几条结构化事实和假设，不请求外部模型。
type ExtractiveSummarizer struct{}

func (ExtractiveSummarizer) Summarize(ctx context.Context, previous Summary, delta []SummaryTurn) (Summary, error) {
	if err := ctx.Err(); err != nil {
		return Summary{}, err
	}
	out, err := candidates(previous, delta)
	if err != nil {
		return Summary{}, err
	}
	out.Facts = out.Facts[max(0, len(out.Facts)-maxFacts):]
	out.Hypotheses = out.Hypotheses[max(0, len(out.Hypotheses)-maxHypotheses):]
	return out, nil
}

// 必须有序且完整匹配。改动数字、时间、问次、工具或证据 ID 都会被拒绝。
func isSelection[T comparable](selected, source []T) bool {
	for _, item := range selected {
		i := slices.Index(source, item)
		if i < 0 {
			return false
		}
		source = source[i+1:]
	}
	return true
}

func validateSummary(draft, allowed Summary) error {
	if draft.Through != allowed.Through || len(draft.Facts) > maxFacts || len(draft.Hypotheses) > maxHypotheses ||
		!isSelection(draft.Facts, allowed.Facts) || !isSelection(draft.Hypotheses, allowed.Hypotheses) {
		return ErrInvalidSummary
	}
	return nil
}

// 仅修改当前请求的副本。调用方在整轮成功时才把结果提交到任务。
type summaryState struct {
	previous Summary
	pending  []SummaryTurn
}

func (s *summaryState) advance(ctx context.Context, summarizer Summarizer, n int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if n <= 0 || n > len(s.pending) || n > maxSummaryBatch {
		return ErrInvalidSummary
	}
	delta := s.pending[:n]
	allowed, err := candidates(s.previous, delta)
	if err != nil {
		return err
	}
	// 摘要器不能通过修改传入的切片来更改核验依据或已提交的旧摘要。
	input := slices.Clone(delta)
	for i := range input {
		input[i].Facts = slices.Clone(input[i].Facts)
	}
	prev := s.previous
	prev.Facts = slices.Clone(prev.Facts)
	prev.Hypotheses = slices.Clone(prev.Hypotheses)
	draft, err := summarizer.Summarize(ctx, prev, input)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateSummary(draft, allowed); err != nil {
		return err
	}
	s.previous = Summary{Through: allowed.Through, Facts: slices.Clone(draft.Facts), Hypotheses: slices.Clone(draft.Hypotheses)}
	s.pending = s.pending[n:]
	return nil
}
