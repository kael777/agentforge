package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/chat"
)

func TestLesson(t *testing.T) {
	for _, tc := range []struct {
		name         string
		args         []string
		want, absent []string
	}{
		{"text", nil, []string{"本机模拟", "POST /chat/completions", `"model": "deepseek-flash"`, `"max_tokens": 128`, `"type": "disabled"`, "finish_reason=stop", "usage=unknown"}, []string{`"tools"`, "http_overview"}},
		{"tool", []string{"--tools"}, []string{`"tools"`, `"name": "http_overview"`, "finish_reason=tool_calls", `id="c1"`, "未执行工具"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DEEPSEEK_API_KEY", "")
			t.Setenv("OPENAI_API_KEY", "unrelated")
			var out bytes.Buffer
			if err := run(t.Context(), tc.args, &out); err != nil {
				t.Fatal(err)
			}
			for _, s := range tc.want {
				if !strings.Contains(out.String(), s) {
					t.Errorf("missing %q in %s", s, out.String())
				}
			}
			for _, s := range append(tc.absent, "Authorization", "local-placeholder", "unrelated", "reasoning_content") {
				if strings.Contains(out.String(), s) {
					t.Errorf("unexpected %s", s)
				}
			}
		})
	}
}

func TestNoAccidentalCloudRequest(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "unrelated")
	var out bytes.Buffer
	if err := run(t.Context(), []string{"--live"}, &out); !errors.Is(err, chat.ErrMissingKey) {
		t.Fatalf("缺少 DeepSeek 密钥: %v", err)
	}
	for _, args := range [][]string{{"--live", "my-secret"}, {"--key", "my-secret"}, {"--live", "--url", "http://example.test"}} {
		out.Reset()
		err := run(t.Context(), args, &out)
		if err == nil || errors.Is(err, chat.ErrMissingKey) || strings.Contains(err.Error()+out.String(), "my-secret") {
			t.Error("参数应先于配置检查，不能打印传入内容")
		}
	}
}
