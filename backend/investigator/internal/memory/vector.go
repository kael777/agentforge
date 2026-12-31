// Package memory 提供可替换的文本向量和相似度计算。授权由任务宿主负责。
package memory

import (
	"context"
	"math"
	"strings"
)

// 不同 Space 的向量即使维度相同也不能比较。没有可检索的词时返回 nil, nil。
type Embedder interface {
	Space() string
	Embed(ctx context.Context, text string) ([]float64, error)
}

// Metrics 用固定的五个概念演示向量计算。改动词表或顺序需要更新版本。
type Metrics struct{}

func (Metrics) Space() string { return "metrics-v1" }

func (Metrics) Embed(ctx context.Context, text string) ([]float64, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	axes := [][]string{
		{"5xx", "500", "502", "503", "504", "服务端报错", "服务端错误", "服务器报错", "服务器错误"},
		{"请求", "访问量", "流量", "http"},
		{"采样", "覆盖", "采集", "scrape"},
		{"网关", "nginx", "gateway"},
		{"实例", "副本", "instance"},
	}
	text = strings.ToLower(text)
	vector := make([]float64, len(axes))
	found := false
	for i, words := range axes {
		for _, word := range words {
			if strings.Contains(text, word) {
				vector[i], found = 1, true
				break
			}
		}
	}
	if !found {
		return nil, nil
	}
	return vector, nil
}

// Cosine 计算夹角余弦。无效向量与合法的垂直向量（相似度 0）要区分。
func Cosine(a, b []float64) (float64, bool) {
	if len(a) != len(b) {
		return 0, false
	}
	var dot, aa, bb float64
	for i, x := range a {
		dot += x * b[i]
		aa += x * x
		bb += b[i] * b[i]
	}
	if aa == 0 || bb == 0 || math.IsInf(aa, 0) || math.IsInf(bb, 0) {
		return 0, false
	}
	score := dot / (math.Sqrt(aa) * math.Sqrt(bb))
	if math.IsNaN(score) || math.IsInf(score, 0) {
		return 0, false
	}
	return max(-1, min(1, score)), true
}
