package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/memory"
)

//go:embed testdata/cases.json
var fixture []byte

//go:embed testdata/challenge.json
var challengeQueries []byte

const cutoff = 3

type dataset struct {
	Documents []struct{ ID, Text string }
	Queries   []struct {
		Query string `json:"q"`
		Want  []string
	}
}

func (d dataset) validate() error {
	ids := map[string]bool{}
	for _, doc := range d.Documents {
		if doc.ID == "" || strings.TrimSpace(doc.Text) == "" || ids[doc.ID] {
			return fmt.Errorf("文档为空或重复 %q", doc.ID)
		}
		ids[doc.ID] = true
	}
	questions := map[string]bool{}
	positive, negative := 0, 0
	for _, q := range d.Queries {
		if strings.TrimSpace(q.Query) == "" || questions[q.Query] || q.Want == nil {
			return fmt.Errorf("问题或标签不完整 %q", q.Query)
		}
		questions[q.Query] = true
		seen := map[string]bool{}
		for _, id := range q.Want {
			if !ids[id] || seen[id] {
				return fmt.Errorf("未知或重复的相关文档 %q", id)
			}
			seen[id] = true
		}
		if len(q.Want) > 0 {
			positive++
		} else {
			negative++
		}
	}
	if positive == 0 || negative == 0 {
		return errors.New("缺少正例或无答案问题")
	}
	return nil
}

type trial struct {
	Query       string
	Want, Found []string
	Matches     []memory.Match
}

type scores struct {
	Positives, Negatives                  int
	Recall, Precision, MRR, Top1, Abstain float64
	HitPrecision                          float64
}

// 对有答案的问题做宏平均。无答案问题没有召回率分母，单独计算正确留空比例。
func score(rows []trial) scores {
	var s scores
	var relevant, returned int
	for _, r := range rows {
		returned += min(cutoff, len(r.Found))
		if len(r.Want) == 0 {
			s.Negatives++
			if len(r.Found) == 0 {
				s.Abstain++
			}
			continue
		}
		s.Positives++
		hits := 0
		for i, id := range r.Found[:min(cutoff, len(r.Found))] {
			if !slices.Contains(r.Want, id) || slices.Contains(r.Found[:i], id) {
				continue
			}
			if i == 0 {
				s.Top1++
			}
			if hits == 0 {
				s.MRR += 1 / float64(i+1)
			}
			hits++
			relevant++
		}
		s.Recall += float64(hits) / float64(len(r.Want))
		s.Precision += float64(hits) / cutoff
	}
	n := float64(max(s.Positives, 1))
	s.Recall /= n
	s.Precision /= n
	s.Top1 /= n
	s.MRR /= n
	s.Abstain /= float64(max(s.Negatives, 1))
	s.HitPrecision = float64(relevant) / float64(max(returned, 1))
	return s
}

type method struct {
	Mode   memory.Mode
	Stats  scores
	MeanUS float64
	Rows   []trial
}

type results struct {
	Challenge             bool
	Documents, K, Repeats int
	Methods               []method
}

func evaluate(ctx context.Context, repeats int, challenge bool) (results, error) {
	var out results
	var data dataset
	if err := json.Unmarshal(fixture, &data); err != nil {
		return out, err
	}
	if challenge {
		out.Challenge = true
		data.Queries = nil
		if err := json.Unmarshal(challengeQueries, &data.Queries); err != nil {
			return out, err
		}
	}
	if err := data.validate(); err != nil {
		return out, err
	}
	if repeats < 1 {
		return out, errors.New("至少运行一次")
	}
	out.Documents, out.K, out.Repeats = len(data.Documents), cutoff, repeats
	// 建索引只读取文档正文。相关性标签不会传给检索器。
	embed := memory.Metrics{}
	docs := make([]memory.Document, len(data.Documents))
	for i, d := range data.Documents {
		v, err := embed.Embed(ctx, d.Text)
		if err != nil {
			return out, err
		}
		docs[i] = memory.Document{Text: d.Text, Vector: v}
	}
	index, err := memory.NewIndex(ctx, docs, true)
	if err != nil {
		return out, err
	}
	for _, mode := range []memory.Mode{memory.BM25, memory.Exact, memory.Approx, memory.Hybrid, memory.Rerank, memory.GraphRerank} {
		m := method{Mode: mode}
		var elapsed time.Duration
		for _, q := range data.Queries {
			v, err := embed.Embed(ctx, q.Query)
			if err != nil {
				return out, err
			}
			var matches []memory.Match
			// 单次查询可能短于本机时钟精度。整批计时，只统计检索部分。
			start := time.Now()
			for range repeats {
				matches, err = index.Search(ctx, q.Query, v, mode, cutoff)
				if err != nil {
					return out, err
				}
			}
			elapsed += time.Since(start)
			row := trial{Query: q.Query, Want: q.Want, Found: []string{}, Matches: matches}
			for _, hit := range matches {
				row.Found = append(row.Found, data.Documents[hit.Index].ID)
			}
			m.Rows = append(m.Rows, row)
		}
		m.Stats = score(m.Rows)
		m.MeanUS = float64(elapsed) / 1e3 / float64(len(data.Queries)*repeats)
		out.Methods = append(out.Methods, m)
	}
	return out, nil
}
