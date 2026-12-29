package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestOfflineLesson(t *testing.T) {
	for _, tc := range []struct{ target, want string }{{"demo/shop", "200 次请求，5 次 5xx"}, {"demo/blog", "37 次请求，0 次 5xx"}} {
		var out bytes.Buffer
		if err := run(t.Context(), []string{tc.target}, &out); err != nil {
			t.Fatal(err)
		}
		trace := out.String()
		for _, part := range []string{"FunctionCall", "http_overview", "c1", "FunctionResponse", "E001", "FinalResponse", tc.want} {
			if !strings.Contains(trace, part) {
				t.Fatalf("缺少 %s，输出 %s", part, trace)
			}
		}
	}
	for _, args := range [][]string{nil, {"--live", "demo/shop"}, {"prod/shop"}} {
		var out bytes.Buffer
		if err := run(t.Context(), args, &out); err == nil || out.Len() != 0 {
			t.Fatal(args, out.String())
		}
	}
}
