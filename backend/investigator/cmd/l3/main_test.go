package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestLesson(t *testing.T) {
	for _, tc := range []struct {
		args     []string
		count    string
		requests int
	}{
		{[]string{"demo/shop"}, "200 次请求，5 次 5xx", 3},
		{[]string{"--window", "5m", "demo/shop"}, "96 次请求，0 次 5xx", 2},
		{[]string{"demo/blog"}, "37 次请求，0 次 5xx", 2},
	} {
		var log bytes.Buffer
		if err := run(t.Context(), tc.args, &log); err != nil {
			t.Fatal(err)
		}
		s := log.String()
		if strings.Count(s, "[模型第") != tc.requests || !strings.Contains(s, tc.count) ||
			!strings.Contains(s, "c1 → E001") || !strings.Contains(s, "stop") || strings.Contains(s, "local-placeholder") {
			t.Fatal(s)
		}
		for _, want := range []string{"scrape_status", "c2 → E002", "实例 3/3，网关 2/2"} {
			if strings.Contains(s, want) != (tc.requests == 3) {
				t.Fatal(s)
			}
		}
	}
}

func TestLocalOnly(t *testing.T) {
	for _, args := range [][]string{nil, {"--live", "demo/shop"}, {"prod/shop"}, {"--window", "10m", "demo/shop"}} {
		var log bytes.Buffer
		if err := run(t.Context(), args, &log); err == nil || log.Len() != 0 {
			t.Fatal(args, log.String())
		}
	}
}
