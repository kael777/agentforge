package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestLesson(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"demo/shop"}, "API 共 200 次请求，5 次 5xx"},
		{[]string{"demo/blog"}, "API 共 37 次请求，0 次 5xx"},
		{[]string{"--tool", "scrape_status", "demo/shop"}, "实例采样 3/3，网关采样 2/2"},
	} {
		var out bytes.Buffer
		if err := run(t.Context(), tc.args, &out); err != nil {
			t.Fatal(err)
		}
		trace := out.String()
		if strings.Count(trace, "POST /chat/completions") != 2 || !strings.Contains(trace, tc.want) || !strings.Contains(trace, `"tool_call_id": "c1"`) || !strings.Contains(trace, "E001") || strings.Contains(trace, "local-placeholder") {
			t.Fatalf("wrong trace %s", trace)
		}
	}
}

func TestLessonRejectsOtherTargetsAndLiveMode(t *testing.T) {
	for _, args := range [][]string{nil, {"prod/shop"}, {"--live", "demo/shop"}, {"--tool", "run_shell", "demo/shop"}} {
		var out bytes.Buffer
		if err := run(t.Context(), args, &out); err == nil || out.Len() != 0 {
			t.Fatalf("unsafe run %v", args)
		}
	}
}
