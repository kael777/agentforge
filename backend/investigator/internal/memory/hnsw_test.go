package memory

import (
	"context"
	"errors"
	"math/rand/v2"
	"slices"
	"testing"
)

// 比较独立随机查询与全量扫描，同时防止把扫描伪装成图搜索。
func TestHNSWRecall(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 9))
	vector := func() []float64 {
		v := make([]float64, 12)
		for i := range v {
			v[i] = r.NormFloat64()
		}
		return v
	}
	vectors := make([][]float64, 512)
	for i := range vectors {
		vectors[i] = vector()
	}
	g, err := NewHNSW(t.Context(), vectors, 8, 40)
	if err != nil {
		t.Fatal(err)
	}
	if len(g.links[g.entry]) < 2 {
		t.Fatal("没有上层入口")
	}
	for i, layers := range g.links {
		for layer, edges := range layers {
			if len(edges) > 16 {
				t.Fatal("邻居过多", i)
			}
			for _, j := range edges {
				if j == i || layer >= len(g.links[j]) {
					t.Fatal("非法边", i, j, layer)
				}
			}
		}
	}
	var hits, cost int
	for range 30 {
		q := vector()
		want := make([]Neighbor, len(vectors))
		for i, v := range vectors {
			s, _ := Cosine(q, v)
			want[i] = Neighbor{i, s}
		}
		slices.SortFunc(want, func(a, b Neighbor) int {
			if a.Score > b.Score {
				return -1
			}
			if a.Score < b.Score {
				return 1
			}
			return 0
		})
		got, visited, err := g.Search(t.Context(), q, 5, 24)
		if err != nil || len(got) != 5 {
			t.Fatal(got, err)
		}
		cost += visited
		seen := map[int]bool{}
		for i, n := range got {
			if seen[n.Index] || i > 0 && got[i-1].Score < n.Score {
				t.Fatal(got)
			}
			seen[n.Index] = true
			if slices.Contains(want[:5], n) {
				hits++
			}
		}
	}
	t.Logf("Recall@5 %.3f，平均比较 %.1f / 512", float64(hits)/150, float64(cost)/30)
	if hits < 135 || cost >= 30*512 {
		t.Fatal(hits, cost)
	}
}

func TestHNSWBoundaries(t *testing.T) {
	ctx := t.Context()
	if _, err := NewHNSW(ctx, [][]float64{{1}, {1, 0}}, 4, 16); err == nil {
		t.Fatal("混用维度")
	}
	if _, err := NewHNSW(ctx, nil, 1, 1); err == nil {
		t.Fatal("无效参数")
	}
	g, err := NewHNSW(ctx, [][]float64{nil, {1, 0}, {0, 1}}, 4, 16)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := g.Search(ctx, []float64{0, 1}, 10, 12)
	if err != nil || len(got) != 2 || got[0].Index != 2 {
		t.Fatal(got, err)
	}
	if _, _, err := g.Search(ctx, []float64{0}, 1, 1); err == nil {
		t.Fatal("无效查询")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := g.Search(canceled, []float64{0, 1}, 1, 1); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := NewHNSW(canceled, nil, 4, 16); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
