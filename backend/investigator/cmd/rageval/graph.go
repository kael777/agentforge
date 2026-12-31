package main

import (
	"context"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/memory"
)

type graphRun struct {
	EF                          int
	Recall, Comparisons, MeanUS float64
}

type graphReport struct {
	Documents, Dimensions, Queries, K, M, EFConstruction, Rounds int
	BuildMS, ExactMeanUS                                         float64
	Searches                                                     []graphRun
}

// 独立随机查询，防止通过查询自身获得虚高的近邻召回率。
// 精确基线只维护有序的前 k 个，避免把全量排序开销算进必需成本。
func exactTop(vectors [][]float64, q []float64, k int) []memory.Neighbor {
	best := make([]memory.Neighbor, 0, k+1)
	for i, v := range vectors {
		s, _ := memory.Cosine(q, v)
		if len(best) == k && s <= best[k-1].Score {
			continue
		}
		j := len(best)
		for j > 0 && best[j-1].Score < s {
			j--
		}
		best = slices.Insert(best, j, memory.Neighbor{Index: i, Score: s})
		best = best[:min(k, len(best))]
	}
	return best
}

func compareGraph(ctx context.Context) (graphReport, error) {
	r := graphReport{Documents: 1024, Dimensions: 32, Queries: 80, K: 10, M: 8, EFConstruction: 48, Rounds: 7}
	rng := rand.New(rand.NewPCG(46, 2))
	vectors := func(n int) [][]float64 {
		out := make([][]float64, n)
		for i := range out {
			out[i] = make([]float64, r.Dimensions)
			for j := range out[i] {
				out[i][j] = rng.NormFloat64()
			}
		}
		return out
	}
	corpus, queries := vectors(r.Documents), vectors(r.Queries)
	start := time.Now()
	graph, err := memory.NewHNSW(ctx, corpus, r.M, r.EFConstruction)
	if err != nil {
		return r, err
	}
	r.BuildMS = float64(time.Since(start)) / 1e6
	var truth [][]memory.Neighbor
	for _, ef := range []int{0, 10, 32, 96} {
		var hits, cost int
		// ef=0 表示全量基线。对整批计时，取多轮批均值的中位数，降低时钟粒度和调度的影响。
		results := make([][]memory.Neighbor, len(queries))
		durations := make([]time.Duration, r.Rounds)
		for round := range r.Rounds {
			cost = 0
			start := time.Now()
			for i, q := range queries {
				if err := ctx.Err(); err != nil {
					return r, err
				}
				if ef == 0 {
					results[i] = exactTop(corpus, q, r.K)
					continue
				}
				found, compared, err := graph.Search(ctx, q, r.K, ef)
				if err != nil {
					return r, err
				}
				cost += compared
				results[i] = found
			}
			durations[round] = time.Since(start)
		}
		slices.Sort(durations)
		elapsed := durations[len(durations)/2]
		if ef == 0 {
			truth = results
			r.ExactMeanUS = float64(elapsed) / 1e3 / float64(r.Queries)
			continue
		}
		for i, found := range results {
			for _, n := range found {
				if slices.ContainsFunc(truth[i], func(w memory.Neighbor) bool { return w.Index == n.Index }) {
					hits++
				}
			}
		}
		r.Searches = append(r.Searches, graphRun{EF: ef, Recall: float64(hits) / float64(r.Queries*r.K),
			Comparisons: float64(cost) / float64(r.Queries), MeanUS: float64(elapsed) / 1e3 / float64(r.Queries)})
	}
	return r, nil
}
