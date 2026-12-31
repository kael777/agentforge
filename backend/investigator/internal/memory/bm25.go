package memory

import (
	"math"
	"strings"
	"unicode"
)

// 连续汉字取相邻二字，英文和数字保留完整标识符，如 5xx、http_overview。
func terms(text string) []string {
	var out []string
	var word strings.Builder
	flush := func() {
		if word.Len() > 0 {
			out = append(out, word.String())
			word.Reset()
		}
	}
	var prev rune
	for _, r := range strings.ToLower(text) {
		if unicode.Is(unicode.Han, r) {
			flush()
			if prev != 0 {
				out = append(out, string([]rune{prev, r}))
			}
			prev = r
			continue
		}
		prev = 0
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' {
			word.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

type posting struct{ doc, frequency int }

type bm25 struct {
	postings map[string][]posting
	length   []int
	average  float64
}

// 倒排表以词为键。每个词在每篇文档中只占一行，所以表长就是文档频率 df。
func newBM25(corpus [][]string) bm25 {
	b := bm25{postings: make(map[string][]posting), length: make([]int, len(corpus))}
	for id, words := range corpus {
		b.length[id] = len(words)
		b.average += float64(len(words))
		for _, term := range words {
			rows := b.postings[term]
			if len(rows) == 0 || rows[len(rows)-1].doc != id {
				rows = append(rows, posting{doc: id})
			}
			rows[len(rows)-1].frequency++
			b.postings[term] = rows
		}
	}
	if len(corpus) > 0 {
		b.average /= float64(len(corpus))
	}
	return b
}

func (b bm25) score(query []string) map[int]float64 {
	const k1, lengthWeight = 1.2, 0.75
	n := float64(len(b.length))
	scores := make(map[int]float64)
	seen := make(map[string]bool)
	for _, word := range query {
		if seen[word] {
			continue
		}
		seen[word] = true
		rows := b.postings[word]
		df := float64(len(rows))
		idf := math.Log1p((n - df + 0.5) / (df + 0.5))
		for _, row := range rows {
			tf := float64(row.frequency)
			ratio := float64(b.length[row.doc]) / b.average
			norm := 1 - lengthWeight + lengthWeight*ratio
			scores[row.doc] += idf * tf * (k1 + 1) / (tf + k1*norm)
		}
	}
	return scores
}
