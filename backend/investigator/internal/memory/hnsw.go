package memory

import (
	"cmp"
	"context"
	"errors"
	"math/rand/v2"
	"slices"
)

type Neighbor struct {
	Index int
	Score float64
}

// 同分时保留输入次序。业务层在建索引前确定同分优先级。
func nearer(a, b Neighbor) int {
	return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(a.Index, b.Index))
}

// HNSW 是建好后只读的分层近邻图。links[i][level] 存放该点在这一层的邻居编号。
type HNSW struct {
	vectors [][]float64
	links   [][][]int
	entry   int
}

// 固定种子便于重现实验。空向量表示仅能参加关键词检索的文档。
func NewHNSW(ctx context.Context, vectors [][]float64, m, efBuild int) (*HNSW, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if m < 2 || efBuild < m {
		return nil, errors.New("HNSW 要求 efConstruction >= M >= 2")
	}
	g := &HNSW{entry: -1, vectors: make([][]float64, len(vectors)), links: make([][][]int, len(vectors))}
	rng := rand.New(rand.NewPCG(46, 1))
	for i, v := range vectors {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(v) == 0 {
			continue
		}
		if _, ok := Cosine(v, v); !ok || g.entry >= 0 && len(v) != len(g.vectors[g.entry]) {
			return nil, errors.New("HNSW 向量无效或维度不一致")
		}
		level := 0
		for level < 24 && rng.IntN(m) == 0 {
			level++
		}
		g.vectors[i] = slices.Clone(v)
		g.links[i] = make([][]int, level+1)
		if g.entry < 0 {
			g.entry = i
			continue
		}
		top := len(g.links[g.entry]) - 1
		start := g.entry
		for l := top; l >= 0; l-- {
			// 高于新点的层只做贪心导航。进入新点所在的层才开始连边。
			width := 1
			if l <= level {
				width = efBuild
			}
			best, _, err := g.layer(ctx, v, start, l, width)
			if err != nil {
				return nil, err
			}
			start = best[0].Index
			if l > level {
				continue
			}
			for _, n := range best[:min(m, len(best))] {
				g.links[i][l] = append(g.links[i][l], n.Index)
				limit := m
				if l == 0 {
					limit = 2 * m
				}
				g.linkBack(n.Index, i, l, limit)
			}
		}
		if level > top {
			g.entry = i
		}
	}
	return g, nil
}

// 反向边超出容量时移除最远邻居。教学版使用最近邻选择，不做多样性剪枝。
func (g *HNSW) linkBack(from, to, level, limit int) {
	edges := append(g.links[from][level], to)
	if len(edges) > limit {
		worst := 0
		low := 2.0
		for j, id := range edges {
			score, _ := Cosine(g.vectors[from], g.vectors[id])
			if score < low {
				low = score
				worst = j
			}
		}
		edges = slices.Delete(edges, worst, worst+1)
	}
	g.links[from][level] = edges
}

// 两个短的有序列表分别记录待探索节点和当前最近的 ef 个候选。
// 返回本层实际进行的余弦比较次数，跨层访问同一节点会重新计算。
func (g *HNSW) layer(ctx context.Context, q []float64, start, level, ef int) ([]Neighbor, int, error) {
	score, _ := Cosine(q, g.vectors[start])
	best := []Neighbor{{start, score}}
	queue := slices.Clone(best)
	visited := map[int]bool{start: true}
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, len(visited), err
		}
		next := queue[0]
		queue = queue[1:]
		if len(best) == ef && nearer(next, best[len(best)-1]) > 0 {
			break
		}
		for _, id := range g.links[next.Index][level] {
			if visited[id] {
				continue
			}
			visited[id] = true
			s, _ := Cosine(q, g.vectors[id])
			candidate := Neighbor{id, s}
			pos, _ := slices.BinarySearchFunc(best, candidate, nearer)
			if pos >= ef {
				continue
			}
			best = slices.Insert(best, pos, candidate)
			best = best[:min(ef, len(best))]
			pos, _ = slices.BinarySearchFunc(queue, candidate, nearer)
			queue = slices.Insert(queue, pos, candidate)
		}
	}
	return best, len(visited), nil
}

// Search 高层每次保留一个入口，底层保留至多 efSearch 个候选，再取前 k 个。
func (g *HNSW) Search(ctx context.Context, q []float64, k, efSearch int) ([]Neighbor, int, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	if _, ok := Cosine(q, q); !ok || k < 1 || efSearch < k {
		return nil, 0, errors.New("无效的查询向量或 HNSW 搜索宽度")
	}
	if g.entry < 0 {
		return nil, 0, nil
	}
	if len(q) != len(g.vectors[g.entry]) {
		return nil, 0, errors.New("HNSW 查询维度不匹配")
	}
	start := g.entry
	compared := 0
	for level := len(g.links[start]) - 1; level >= 0; level-- {
		width := 1
		if level == 0 {
			width = efSearch
		}
		best, n, err := g.layer(ctx, q, start, level, width)
		compared += n
		if err != nil {
			return nil, compared, err
		}
		if level == 0 {
			return best[:min(k, len(best))], compared, nil
		}
		start = best[0].Index
	}
	return nil, compared, nil
}
