package chat

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
)

func question() agent.CompletionRequest {
	return agent.CompletionRequest{
		Model: "deepseek-flash", MaxOutputTokens: 128,
		Messages: []agent.Message{{Role: agent.RoleSystem, Content: "只根据证据回答"}, {Role: agent.RoleUser, Content: "最近有 5xx 吗？"}},
		Tools:    []agent.ToolDefinition{{Name: "http_overview", Description: "查看 HTTP 请求与错误数", InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)}},
	}
}

func local(t *testing.T, v Vendor, h http.HandlerFunc) *Provider {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	p, err := NewLocal(v, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func reply(w http.ResponseWriter, code int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = io.WriteString(w, body)
}

const callResponse = `{"choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":null,"reasoning_content":"private-thought","tool_calls":[{"id":"c1","type":"function","function":{"name":"http_overview","arguments":"{}"}}]}}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`

func TestChatContract(t *testing.T) {
	for _, tc := range []struct {
		vendor      Vendor
		path, model string
	}{{OpenAI, "/v1/chat/completions", "openai-test-model"}, {DeepSeek, "/chat/completions", "deepseek-flash"}} {
		t.Run(string(tc.vendor), func(t *testing.T) {
			// 用无效的外部默认值检测 SDK 有没有绕过宿主选择。
			t.Setenv("OPENAI_BASE_URL", "http://127.0.0.1:1/ignored")
			t.Setenv("OPENAI_CUSTOM_HEADERS", "X-Other: private")
			t.Setenv("OPENAI_PROJECT_ID", "other-project")
			t.Setenv("OPENAI_API_KEY", "unrelated")
			t.Setenv("DEEPSEEK_API_KEY", "unrelated")
			var n atomic.Int32
			p := local(t, tc.vendor, func(w http.ResponseWriter, r *http.Request) {
				n.Add(1)
				if r.Method != "POST" || r.URL.RequestURI() != tc.path || r.Header.Get("Authorization") != "Bearer local-placeholder" || r.Header.Get("X-Other") != "" || r.Header.Get("OpenAI-Project") != "" {
					t.Error("地址、请求方法或凭据隔离不符合预期")
				}
				var b struct {
					Model    string
					Messages []struct{ Role, Content string }
					Tools    []struct {
						Type     string
						Function struct {
							Name, Description string
							Parameters        json.RawMessage
						}
					}
					MaxTokens     *int `json:"max_tokens"`
					MaxCompletion *int `json:"max_completion_tokens"`
					Stream        bool
					Thinking      *struct{ Type string }
				}
				if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
					t.Error(err)
				}
				if b.Stream || b.Model != tc.model || len(b.Messages) != 2 || b.Messages[0].Role != "system" || b.Messages[0].Content != "只根据证据回答" || b.Messages[1].Role != "user" || b.Messages[1].Content != "最近有 5xx 吗？" {
					t.Error("单轮消息不符")
				}
				if len(b.Tools) != 1 || b.Tools[0].Type != "function" || b.Tools[0].Function.Name != "http_overview" || b.Tools[0].Function.Description != "查看 HTTP 请求与错误数" {
					t.Error("工具声明丢失")
				} else {
					var schema struct {
						Type       string
						Properties map[string]any
						Extra      *bool `json:"additionalProperties"`
					}
					if json.Unmarshal(b.Tools[0].Function.Parameters, &schema) != nil || schema.Type != "object" || schema.Properties == nil || len(schema.Properties) != 0 || schema.Extra == nil || *schema.Extra {
						t.Error("工具参数必须是空对象")
					}
				}
				if tc.vendor == DeepSeek {
					if b.MaxTokens == nil || *b.MaxTokens != 128 || b.MaxCompletion != nil || b.Thinking == nil || b.Thinking.Type != "disabled" {
						t.Error("DeepSeek 参数不符")
					}
				} else if b.MaxCompletion == nil || *b.MaxCompletion != 128 || b.MaxTokens != nil || b.Thinking != nil {
					t.Error("OpenAI 参数不符")
				}
				reply(w, 200, callResponse)
			})
			req := question()
			req.Model = tc.model
			got, err := p.Complete(t.Context(), req)
			if err != nil || n.Load() != 1 || got.Message.Role != agent.RoleAssistant || got.FinishReason != agent.FinishReasonToolCalls || len(got.Message.ToolCalls) != 1 {
				t.Fatalf("单轮调用 %d 次, err=%v", n.Load(), err)
			}
			c := got.Message.ToolCalls[0]
			if c.ID != "c1" || c.Name != "http_overview" || string(c.Arguments) != "{}" || !got.UsageKnown || got.Usage != (agent.TokenUsage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15}) {
				t.Error("调用 ID、参数或用量丢失")
			}
			raw, _ := json.Marshal(got)
			if strings.Contains(string(raw), "private-thought") {
				t.Error("保存了非公开推理字段")
			}
		})
	}
}

func TestDeepSeekConfig(t *testing.T) {
	t.Setenv("OPENAI_BASE_URL", "https://invalid.example")
	for _, tc := range []struct {
		vendor   Vendor
		url, key string
	}{{DeepSeek, "https://api.deepseek.com", "DEEPSEEK_API_KEY"}, {OpenAI, "https://api.openai.com/v1", "OPENAI_API_KEY"}} {
		cfg, err := settings(tc.vendor)
		if err != nil || cfg.origin+cfg.path != tc.url || cfg.keyEnv != tc.key {
			t.Errorf("unexpected %s config", tc.vendor)
		}
	}
	for _, url := range []string{"http://example.test:3000", "http://127.0.0.1:1234/path", "http://user@127.0.0.1:4321", "http://127.0.0.1:80?next=other"} {
		if _, err := NewLocal(DeepSeek, url); err == nil {
			t.Errorf("unsafe local origin %s", url)
		}
	}
}

func TestNoCredentialFallback(t *testing.T) {
	for _, tc := range []struct {
		vendor        Vendor
		chosen, other string
	}{{DeepSeek, "DEEPSEEK_API_KEY", "OPENAI_API_KEY"}, {OpenAI, "OPENAI_API_KEY", "DEEPSEEK_API_KEY"}} {
		t.Setenv(tc.chosen, " ")
		t.Setenv(tc.other, "unrelated")
		if _, err := New(tc.vendor); !errors.Is(err, ErrMissingKey) {
			t.Errorf("%s 缺少独立凭据应停止", tc.vendor)
		}
	}
	if _, err := New("unknown"); err == nil {
		t.Error("未知供应商")
	}
}

func Test429OneAttempt(t *testing.T) {
	var n atomic.Int32
	p := local(t, DeepSeek, func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		w.Header().Set("Retry-After", "0.01")
		reply(w, 429, `{"error":{"message":"private-body","type":"rate_limit"}}`)
	})
	_, err := p.Complete(t.Context(), question())
	if n.Load() != 1 || !errors.Is(err, ErrRateLimited) || strings.Contains(err.Error(), "private-body") {
		t.Fatalf("429 请求 %d 次或错误未脱敏", n.Load())
	}
}

func TestNoRedirect(t *testing.T) {
	var n atomic.Int32
	p := local(t, DeepSeek, func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		if r.URL.Path == "/next" {
			reply(w, 200, callResponse)
			return
		}
		http.Redirect(w, r, "/next", http.StatusTemporaryRedirect)
	})
	if _, err := p.Complete(t.Context(), question()); err == nil || n.Load() != 1 {
		t.Fatalf("跟随了重定向，次数 %d", n.Load())
	}
}

func TestCancelAndTimeout(t *testing.T) {
	var n atomic.Int32
	p := local(t, DeepSeek, func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.Complete(ctx, question()); !errors.Is(err, context.Canceled) || n.Load() != 0 {
		t.Fatalf("cancel: %v", err)
	}
	ctx, stop := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer stop()
	if _, err := p.Complete(ctx, question()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout: %v", err)
	}
}

func TestTextAndUsage(t *testing.T) {
	for _, usage := range []string{"", `,"usage":null`, `,"usage":{}`, `,"usage":{"prompt_tokens":0,"completion_tokens":0,"total_tokens":0}`} {
		p := local(t, DeepSeek, func(w http.ResponseWriter, r *http.Request) {
			reply(w, 200, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"需要更多证据"}}]`+usage+"}")
		})
		got, err := p.Complete(t.Context(), question())
		if err != nil || got.FinishReason != "stop" || got.Message.Content != "需要更多证据" || got.UsageKnown != strings.Contains(usage, "total_tokens") {
			t.Errorf("usage %q: %+v %v", usage, got, err)
		}
	}
}

func TestInvalidResponse(t *testing.T) {
	for _, body := range []string{`{"choices":[]}`, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":" "}}]}`, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant"}}]}`, strings.Replace(callResponse, `"{}"`, `"invalid"`, 1), strings.Replace(callResponse, `"c1"`, `""`, 1)} {
		p := local(t, DeepSeek, func(w http.ResponseWriter, r *http.Request) { reply(w, 200, body) })
		if _, err := p.Complete(t.Context(), question()); !errors.Is(err, ErrInvalidResponse) {
			t.Fatalf("invalid response: %v", err)
		}
	}
}

func TestInvalidRequestBeforeHTTP(t *testing.T) {
	var n atomic.Int32
	p := local(t, DeepSeek, func(w http.ResponseWriter, r *http.Request) { n.Add(1); reply(w, 200, callResponse) })
	for _, change := range []func(*agent.CompletionRequest){
		func(r *agent.CompletionRequest) { r.Model = "" },
		func(r *agent.CompletionRequest) { r.MaxOutputTokens = 0 },
		func(r *agent.CompletionRequest) { r.Messages = nil },
		func(r *agent.CompletionRequest) { r.Messages[1].Role = agent.RoleTool },
		func(r *agent.CompletionRequest) { r.Messages[1].ToolResult = &agent.ToolResult{} },
		func(r *agent.CompletionRequest) { r.Tools[0].InputSchema = json.RawMessage(`[]`) },
	} {
		req := question()
		change(&req)
		if _, err := p.Complete(t.Context(), req); !errors.Is(err, ErrInvalidRequest) || n.Load() != 0 {
			t.Fatalf("非法请求发到服务端，次数 %d，错误 %v", n.Load(), err)
		}
	}
}
