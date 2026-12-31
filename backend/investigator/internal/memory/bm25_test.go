package memory

import (
	"math"
	"slices"
	"testing"
)

func TestTerms(t *testing.T) {
	got := terms("网关采样 ECONNRESET，http_overview 的 5XX")
	if !slices.Equal(got, []string{"网关", "关采", "采样", "econnreset", "http_overview", "5xx"}) {
		t.Fatal(got)
	}
}

func TestBM25(t *testing.T) {
	// 两条等长记录，稀有词 IDF=ln2。公共词 IDF=ln1.2，重复查询词只计一次。
	b := newBM25([][]string{terms("API ECONNRESET"), terms("API timeout")})
	got := b.score(terms("api econnreset ECONNRESET"))
	if math.Abs(got[0]-math.Log(2.4)) > 1e-9 || math.Abs(got[1]-math.Log(1.2)) > 1e-9 {
		t.Fatal(got)
	}
	b = newBM25([][]string{terms("api"), terms("api api"), terms("api sample"), nil})
	got = b.score(terms("api"))
	if !(got[1] > got[0] && got[1] < 2*got[0] && got[2] < got[0] && got[3] == 0) {
		t.Fatal(got)
	}
	if got := newBM25(nil).score(terms("api")); len(got) != 0 {
		t.Fatal(got)
	}
}
