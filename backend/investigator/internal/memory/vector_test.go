package memory

import (
	"context"
	"errors"
	"math"
	"slices"
	"testing"
)

func TestCosine(t *testing.T) {
	for _, tc := range []struct {
		name string
		a, b []float64
		want float64
		ok   bool
	}{
		{"scale", []float64{1, 2}, []float64{2, 4}, 1, true},
		{"diagonal", []float64{1, 0}, []float64{1, 1}, 0.7071067811865476, true},
		{"orthogonal", []float64{1, 0}, []float64{0, 1}, 0, true},
		{"opposite", []float64{-1}, []float64{1}, -1, true},
		{"zero", []float64{0}, []float64{1}, 0, false},
		{"empty", nil, nil, 0, false},
		{"dimensions", []float64{1, 1}, []float64{1}, 0, false},
		{"nan", []float64{math.NaN()}, []float64{1}, 0, false},
		{"inf", []float64{1}, []float64{math.Inf(1)}, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := Cosine(tc.a, tc.b)
			if ok != tc.ok || math.IsNaN(got) || math.Abs(got-tc.want) > 1e-12 {
				t.Fatal(got, ok)
			}
		})
	}
}

func TestMetricEmbedding(t *testing.T) {
	m := Metrics{}
	for _, tc := range []struct {
		text string
		want []float64
	}{
		{"有服务端报错吗", []float64{1, 0, 0, 0, 0}},
		{"API 共 200 次请求，5 次 5xx", []float64{1, 1, 0, 0, 0}},
		{"采样覆盖，实例 3/3，网关 2/2", []float64{0, 0, 1, 1, 1}},
		{"现在呢", nil},
	} {
		v, err := m.Embed(t.Context(), tc.text)
		if err != nil || !slices.Equal(v, tc.want) {
			t.Fatal(tc.text, v, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.Embed(ctx, "查 5XX"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
