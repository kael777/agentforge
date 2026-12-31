package memory

import (
	"context"
	"errors"
	"math"
	"testing"
)

func TestFusionKeepsRanksSeparate(t *testing.T) {
	// doc 1 在两个榜单都居第二，doc 0 和 2 各自只在一张榜单居首。
	lex := []Neighbor{{0, 950}, {1, 300}}
	dense := []Neighbor{{2, 0.92}, {1, 0.61}}
	got := fuse(lex, dense)
	if len(got) != 3 || got[0].Index != 1 || got[0].BM25 != 300 || got[0].Cosine != 0.61 || math.Abs(got[0].RRF-2.0/62) > 1e-10 {
		t.Fatal(got)
	}
}

func TestRerankWeakLexicalEvidence(t *testing.T) {
	ctx := t.Context()
	idx, err := NewIndex(ctx, []Document{{Text: "磁盘空间不足 ENOSPC"}, {Text: "证书即将过期"}, {Text: "网关 ECONNRESET"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	for q, want := range map[string]int{
		"GPU 显存不足": 0, "更新证书失败": 0, "队列空间已满": 0,
		"磁盘空间不足": 1, "历史上有没有 ENOSPC": 1, "网关 error ECONNRESET": 1,
	} {
		hits, err := idx.Search(ctx, q, nil, Rerank, 3)
		if err != nil || len(hits) != want {
			t.Errorf("%s got %v %v", q, hits, err)
		}
	}
}

func TestHybridRetrieval(t *testing.T) {
	docs := []Document{
		{Text: "网关实例采样", Vector: []float64{1, 0}},
		{Text: "网关 ECONNRESET", Vector: []float64{0.6, 0.8}},
		{Text: "ECONNRESET"},
		{Text: "API 共 200 次请求，0 次 5xx", Vector: []float64{0, 1}},
		{Text: "API 共 200 次请求，5 次 5xx", Vector: []float64{0, 1}},
	}
	ctx := t.Context()
	idx, err := NewIndex(ctx, docs, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		mode  Mode
		q     string
		v     []float64
		first int
	}{
		{"keywordOnly", BM25, "econnreset", nil, 2},
		{"exact", Exact, "服务端报错", []float64{0, 1}, 3},
		{"graph", Approx, "服务端报错", []float64{0, 1}, 3},
		{"rareNoVector", Hybrid, "ECONNRESET", nil, 2},
		// 文档 1 在关键词榜第 1、向量榜第 2，超过文档 0 的第 3 和第 1。
		{"both", Hybrid, "网关 ECONNRESET", []float64{1, 0}, 1},
		{"requireCode", Rerank, "网关 ECONNRESET", []float64{1, 0}, 1},
		{"requireCount", GraphRerank, "5次5xx", []float64{0, 1}, 4},
		{"wrongCode", Rerank, "网关 ETIMEDOUT", []float64{1, 0}, -1},
		{"noMatch", Rerank, "天气", nil, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := idx.Search(ctx, tc.q, tc.v, tc.mode, 1)
			if err != nil || tc.first < 0 && len(got) > 0 || tc.first >= 0 && (len(got) != 1 || got[0].Index != tc.first) {
				t.Fatal(got, err)
			}
		})
	}
	bad, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := idx.Search(bad, "5xx", nil, BM25, 2); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := idx.Search(ctx, "x", nil, "bogus", 1); err == nil {
		t.Fatal("未知模式")
	}
	if _, err := idx.Search(ctx, "x", nil, Hybrid, -1); err == nil {
		t.Fatal("无效 k")
	}
}
