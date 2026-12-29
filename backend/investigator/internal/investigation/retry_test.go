package investigation

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
)

// 使用虚拟时钟让第二次 Complete 真正等到自己的截止时间，测试无需等待 20 秒。
func TestBudgetWalkthrough(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		req := example(t)
		req.Limits.MaxModelRetries = 1
		reader := new(measurements)
		start := time.Now()
		var history []agent.Message
		attempts := 0
		model := modelFunc(func(ctx context.Context, in agent.CompletionRequest) (agent.CompletionResponse, error) {
			attempts++
			t.Logf("第 %d 次模型请求，历史 %d 条，已过 %s", attempts, len(in.Messages), time.Since(start))
			switch attempts {
			case 1:
				t.Log("c1 申请 http_overview({})")
				return ask("c1", "http_overview"), nil
			case 2:
				if len(in.Messages) != 3 || in.Messages[2].ToolResult.ToolCallID != "c1" {
					t.Fatal(in.Messages)
				}
				history = in.Messages
				t.Log("c1 已得到 E001，本次模型请求等待超时")
				<-ctx.Done()
				// 即使提供方此时返回迟到的结果，也不能执行其中的工具。
				return ask("late", "scrape_status"), nil
			case 3:
				if !reflect.DeepEqual(in.Messages, history) || reader.reads != 1 {
					t.Fatal("重试改变了历史或重跑了工具")
				}
				t.Log("重试带上原来的 E001，模型换用 c2 申请相同查询")
				return withArgs("c2", " { } "), nil
			case 4:
				if len(in.Messages) != 5 || in.Messages[4].ToolResult.ToolCallID != "c2" ||
					in.Messages[4].ToolResult.Content != in.Messages[2].ToolResult.Content {
					t.Fatal(in.Messages)
				}
				t.Log("c2 复用 E001，模型又用 c3 连续第三次申请相同查询")
				return ask("c3", "http_overview"), nil
			default:
				t.Fatal("不应该有更多请求")
				return agent.CompletionResponse{}, nil
			}
		})
		r := Runner{Model: model, ModelName: "offline", Reader: reader}
		got, err := r.Run(t.Context(), req)
		u := got.Usage
		t.Logf("停止原因 %s，模型请求 %d 次（含重试 %d 次），工具申请 %d 次，缓存命中 %d 次，实际读取 %d 次，保留证据 %d 份",
			got.StopReason, u.ModelCalls, u.ModelRetries, u.ToolCalls, u.CacheHits, reader.reads, len(got.Evidence))
		if !errors.Is(err, errRepeatQuery) || got.StopReason != "repeated_query" || attempts != 4 || u.ModelCalls != 4 || u.ModelRetries != 1 ||
			u.ToolCalls != 3 || u.CacheHits != 1 || reader.reads != 1 || reader.scrapes != 0 || len(got.Evidence) != 1 || got.Evidence[0].ID != "E001" {
			t.Fatal(got, err)
		}
	})
}

func TestModelRetryBudget(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		retries, turns, wantCalls int
		wantDelay                 time.Duration
	}{
		{"off_by_default", 0, 6, 1, 0},
		{"one_retry", 1, 6, 2, 100 * time.Millisecond},
		{"hard_retry_cap", 9, 6, 3, 300 * time.Millisecond},
		{"no_budget", 2, 1, 1, 0},
		{"last_slot", 2, 2, 2, 100 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				req := example(t)
				req.Limits = Limits{MaxTurns: tc.turns, MaxModelRetries: tc.retries}
				timeout := fake.Fail(context.DeadlineExceeded)
				m := fake.New(timeout, timeout, timeout, fake.Reply(answer("不应执行")))
				r := Runner{Model: m, ModelName: "offline", Reader: new(measurements)}
				start := time.Now()
				got, err := r.Run(t.Context(), req)
				calls := m.Requests()
				if !errors.Is(err, context.DeadlineExceeded) || got.StopReason != "deadline" ||
					got.Usage.ModelCalls != tc.wantCalls || got.Usage.ModelRetries != tc.wantCalls-1 ||
					len(calls) != tc.wantCalls || time.Since(start) != tc.wantDelay {
					t.Fatalf("实际请求 %d 次，等待 %s，结果 %+v，错误 %v", len(calls), time.Since(start), got, err)
				}
				if tc.turns == tc.wantCalls && len(calls[len(calls)-1].Tools) != 0 {
					t.Fatal("最后一次请求不能带工具")
				}
			})
		})
	}
}

func TestRetryBudgetSharedAcrossTurns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		req := example(t)
		req.Limits.MaxModelRetries = 1
		m := fake.New(
			fake.Fail(context.DeadlineExceeded),
			fake.Reply(ask("c1", "http_overview")),
			fake.Fail(context.DeadlineExceeded),
			fake.Reply(answer("不应再重试")),
		)
		r := Runner{Model: m, ModelName: "offline", Reader: new(measurements)}
		got, err := r.Run(t.Context(), req)
		if !errors.Is(err, context.DeadlineExceeded) || m.Remaining() != 1 || len(got.Evidence) != 1 ||
			got.Usage.ModelCalls != 3 || got.Usage.ModelRetries != 1 {
			t.Fatal(got, err)
		}
	})
}

func TestRetryCanFinishButCannotRunAnotherTool(t *testing.T) {
	for _, last := range []agent.CompletionResponse{answer("完成"), ask("c2", "scrape_status")} {
		t.Run(string(last.FinishReason), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				req := example(t)
				req.Limits = Limits{MaxTurns: 3, MaxModelRetries: 1}
				last.UsageKnown = true
				last.Usage.TotalTokens = 10
				first := ask("c1", "http_overview")
				first.UsageKnown = true
				first.Usage.TotalTokens = 7
				m := fake.New(fake.Reply(first), fake.Fail(context.DeadlineExceeded), fake.Reply(last))
				reader := new(measurements)
				r := Runner{Model: m, ModelName: "offline", Reader: reader}
				got, err := r.Run(t.Context(), req)
				if last.FinishReason == agent.FinishReasonStop {
					if err != nil || got.Proposal != "完成" {
						t.Fatal(got, err)
					}
				} else if !errors.Is(err, errLimit) {
					t.Fatal(got, err)
				}
				calls := m.Requests()
				if len(calls) != 3 || len(calls[2].Tools) != 0 || !reflect.DeepEqual(calls[1].Messages, calls[2].Messages) ||
					reader.reads != 1 || reader.scrapes != 0 || len(got.Evidence) != 1 || got.Usage.ModelRetries != 1 ||
					got.Usage.TokensKnown || got.Usage.Tokens.TotalTokens != 17 {
					t.Fatal(got, err)
				}
			})
		})
	}
}

func TestRetryStopsDuringBackoff(t *testing.T) {
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(cause.Error(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				req := example(t)
				req.Limits.MaxModelRetries = 1
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if cause == context.Canceled {
					time.AfterFunc(10*time.Millisecond, cancel)
				} else {
					req.Limits.Timeout = 10 * time.Millisecond
				}
				m := fake.New(fake.Fail(context.DeadlineExceeded), fake.Reply(answer("不应执行")))
				r := Runner{Model: m, ModelName: "offline", Reader: new(measurements)}
				start := time.Now()
				got, err := r.Run(ctx, req)
				if !errors.Is(err, cause) || time.Since(start) != 10*time.Millisecond || m.Remaining() != 1 ||
					got.Usage.ModelCalls != 1 || got.Usage.ModelRetries != 0 {
					t.Fatal(got, err)
				}
			})
		})
	}
}

func TestRetryOnlyModelTimeouts(t *testing.T) {
	req := example(t)
	req.Limits.MaxModelRetries = 2
	for _, cause := range []error{context.Canceled, errors.New("rejected")} {
		m := fake.New(fake.Fail(cause), fake.Reply(answer("不应重试")))
		r := Runner{Model: m, ModelName: "offline", Reader: new(measurements)}
		got, err := r.Run(t.Context(), req)
		if !errors.Is(err, cause) || got.Usage.ModelRetries != 0 || m.Remaining() != 1 {
			t.Fatal(got, err)
		}
	}
	r, m, reader := scripted(ask("c1", "http_overview"), answer("不应重试工具"))
	reader.failure = context.DeadlineExceeded
	got, err := r.Run(t.Context(), req)
	if !errors.Is(err, context.DeadlineExceeded) || m.Remaining() != 1 || reader.reads != 1 || got.Usage.ModelRetries != 0 {
		t.Fatal(got, err)
	}
	req.Limits.MaxModelRetries = -1
	got, err = r.Run(t.Context(), req)
	if err == nil || got.StopReason != "invalid_request" || m.Remaining() != 1 {
		t.Fatal(got, err)
	}
}
