package memory

import (
	"cmp"
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
)

type Mode string

const (
	BM25        Mode = "bm25"
	Exact       Mode = "exact"
	Approx      Mode = "hnsw"
	Hybrid      Mode = "hybrid"
	Rerank      Mode = "rerank"
	GraphRerank Mode = "hnsw+rerank"
)

// Document 不带权限信息。调用方只传已经授权、仍有效的文档。
type Document struct {
	Text   string
	Vector []float64
}

type Match struct {
	Index                    int
	BM25, Cosine, RRF, Final float64
}

// DenseSearch 在同一份授权快照内召回候选，返回原文档下标与余弦相似度。
type DenseSearch func(ctx context.Context, query []float64, k int) ([]Neighbor, error)

// Index 是某个授权范围内的只读快照。文档的输入顺序决定同分次序。
type Index struct {
	docs     []Document
	lexical  bm25
	graph    *HNSW
	external DenseSearch
}

// WithDense 共享只读词法索引，给精确、混合和重排模式替换向量来源。
func (idx Index) WithDense(search DenseSearch) *Index {
	idx.external = search
	return &idx
}

func NewIndex(ctx context.Context, docs []Document, buildGraph bool) (*Index, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	idx := &Index{docs: slices.Clone(docs)}
	words := make([][]string, len(docs))
	var vectors [][]float64
	for i, d := range docs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		words[i] = terms(d.Text)
		idx.docs[i].Vector = slices.Clone(d.Vector)
		if buildGraph {
			vectors = append(vectors, d.Vector)
		}
	}
	idx.lexical = newBM25(words)
	if buildGraph {
		g, err := NewHNSW(ctx, vectors, 8, 48)
		if err != nil {
			return nil, err
		}
		idx.graph = g
	}
	return idx, nil
}

func (idx *Index) dense(ctx context.Context, v []float64, k int, approx bool) ([]Neighbor, error) {
	if len(v) == 0 {
		return nil, nil
	}
	var list []Neighbor
	if approx {
		if idx.graph == nil {
			return nil, errors.New("未建立 HNSW 图")
		}
		neighbors, _, err := idx.graph.Search(ctx, v, k, max(k, 24))
		if err != nil {
			return nil, err
		}
		list = neighbors
	} else if idx.external != nil {
		hits, err := idx.external(ctx, v, k)
		if err != nil {
			return nil, err
		}
		seen := make(map[int]bool, len(hits))
		for _, h := range hits {
			if h.Index < 0 || h.Index >= len(idx.docs) || seen[h.Index] || !(h.Score >= -1 && h.Score <= 1) {
				return nil, errors.New("外部向量候选与快照不匹配或分数无效")
			}
			seen[h.Index] = true
		}
		list = slices.Clone(hits)
		slices.SortFunc(list, nearer)
	} else {
		for i, doc := range idx.docs {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if score, ok := Cosine(v, doc.Vector); ok && meetsCutoff(score) {
				list = append(list, Neighbor{i, score})
			}
		}
		slices.SortFunc(list, nearer)
	}
	list = slices.DeleteFunc(list, func(n Neighbor) bool { return !meetsCutoff(n.Score) })
	return list[:min(len(list), k)], nil
}

const (
	minCosine  = 0.5
	rankOffset = 60
)

// 阈值含等号。Go 的 1/(sqrt(2)*sqrt(2)) 比 0.5 小约 1.1e-16。
// 只在过线判断时容忍舍入误差，排序和重排仍用原始得分。
func meetsCutoff(score float64) bool { return score >= minCosine-1e-12 }

// RRF 用各自榜单上的名次投票。余弦和 BM25 原分保留供调试，不直接相加。
func fuse(lexical, dense []Neighbor) []Match {
	byID := make(map[int]Match)
	for lane, list := range [][]Neighbor{lexical, dense} {
		for rank, n := range list {
			m := byID[n.Index]
			m.Index = n.Index
			if lane == 0 {
				m.BM25 = n.Score
			} else {
				m.Cosine = n.Score
			}
			m.RRF += 1 / float64(rankOffset+rank+1)
			m.Final = m.RRF
			byID[n.Index] = m
		}
	}
	out := make([]Match, 0, len(byID))
	for _, m := range byID {
		out = append(out, m)
	}
	slices.SortFunc(out, better)
	return out
}

func better(a, b Match) int {
	return cmp.Or(cmp.Compare(b.Final, a.Final), cmp.Compare(a.Index, b.Index))
}

func (idx *Index) Search(ctx context.Context, q string, v []float64, mode Mode, k int) ([]Match, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if k < 1 {
		return nil, errors.New("k 必须为正数")
	}
	switch mode {
	case BM25, Exact, Approx, Hybrid, Rerank, GraphRerank:
	default:
		return nil, errors.New("未知检索方式")
	}
	// 先扩大候选池，再取最终 k 条。否则第 k+1 名没有机会被重排到第一。
	width := max(12, k)
	var lexical, dense []Neighbor
	words := terms(q)
	if mode != Exact && mode != Approx {
		for id, score := range idx.lexical.score(words) {
			lexical = append(lexical, Neighbor{id, score})
		}
		slices.SortFunc(lexical, nearer)
		lexical = lexical[:min(width, len(lexical))]
	}
	if mode != BM25 {
		var err error
		dense, err = idx.dense(ctx, v, width, mode == Approx || mode == GraphRerank)
		if err != nil {
			return nil, err
		}
	}
	hits := fuse(lexical, dense)
	switch mode {
	case BM25, Exact, Approx:
		for i := range hits {
			hits[i].Final = max(hits[i].BM25, hits[i].Cosine)
			hits[i].RRF = 0
		}
	case Rerank, GraphRerank:
		hits = idx.rerank(q, words, hits)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return hits[:min(len(hits), k)], nil
}

// 课堂中的确定性重排器。对查询和单篇候选联合检查错误码、工具标识符和带单位的计数。
var (
	// 常见系统错误码和下划线标识符要逐字匹配。普通英文单词 error 不属于错误码。
	literal = regexp.MustCompile(`^(e(conn|host|net|addr|time|proto|not|no)[a-z]+|e(rofs|pipe|acces|again|perm|io)|[a-z0-9]+(_[a-z0-9]+)+)$`)
	count   = regexp.MustCompile(`[0-9]+次(请求|5xx)`)
)

func measurements(text string) []string {
	return count.FindAllString(strings.Join(strings.Fields(strings.ToLower(text)), ""), -1)
}

func (idx *Index) rerank(q string, words []string, hits []Match) []Match {
	unique := map[string]bool{}
	for _, w := range words {
		unique[w] = true
	}
	wanted := measurements(q)
	out := hits[:0]
	for _, h := range hits {
		text := idx.docs[h.Index].Text
		values := measurements(text)
		if slices.ContainsFunc(wanted, func(w string) bool { return !slices.Contains(values, w) }) {
			continue
		}
		present := make(map[string]bool)
		for _, w := range terms(text) {
			present[w] = true
		}
		matched := 0
		missing := false
		asciiMatch := false
		for w := range unique {
			if present[w] {
				matched++
				asciiMatch = asciiMatch || w[0] < 128
			} else if literal.MatchString(w) {
				missing = true
			}
		}
		// 长查询只重合一个汉字二元组（如“不足”），且没有其他信号时不引用。
		weak := len(unique) >= 3 && matched == 1 && !asciiMatch && h.Cosine == 0
		if missing || weak {
			continue
		}
		coverage := float64(matched) / float64(max(1, len(unique)))
		// 两路都排第一时 RRF 为 2/61。归一化后与查询词覆盖率和余弦组合。
		consensus := h.RRF * (rankOffset + 1) / 2
		h.Final = 0.25*consensus + 0.4*coverage + 0.35*h.Cosine
		out = append(out, h)
	}
	slices.SortFunc(out, better)
	return out
}
