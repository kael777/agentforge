package investigation

import (
	"context"
	"errors"
	"flag"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
)

var practice = flag.Bool("practice", false, "验收你写的 L3 循环")

// yourLoop 每次只请求一轮模型，所有轮次共用同一个 session。
func yourLoop(ctx context.Context, s *session) (string, error) {
	for {
		reply, err := s.next(ctx)
		if err != nil {
			return "", err
		}

		switch reply.FinishReason {
		case agent.FinishReasonStop:
			return reply.Message.Content, nil
		case agent.FinishReasonToolCalls:
			if err := s.observe(ctx, reply.Message); err != nil {
				return "", err
			}
			// 申请和结果都已追加到历史，下一轮 s.next 会带上它们。
		case agent.FinishReasonLength:
			return "", errLength
		default:
			return "", errResponse
		}
	}
}

func TestLoopPractice(t *testing.T) {
	if !*practice {
		t.Skip("加 -practice 验收 L3 循环")
	}
	first, second := ask("c1", "http_overview"), ask("c2", "scrape_status")
	done := answer("完成")
	short := answer("只生成一半")
	short.FinishReason = agent.FinishReasonLength
	unknown := answer("未知")
	unknown.FinishReason = "unexpected"
	for _, tc := range []struct {
		name            string
		replies         []agent.CompletionResponse
		maxTurns, reads int
		wantErr         error
	}{
		{"stop", []agent.CompletionResponse{done}, 0, 0, nil},
		{"one_tool", []agent.CompletionResponse{first, done}, 0, 1, nil},
		{"two_tools", []agent.CompletionResponse{first, second, done}, 0, 2, nil},
		{"length", []agent.CompletionResponse{first, short}, 0, 1, errLength},
		{"unknown", []agent.CompletionResponse{unknown}, 0, 0, errResponse},
		{"last_turn", []agent.CompletionResponse{first, second}, 2, 1, errLimit},
		{"cancelled", nil, 0, 0, context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, m, reader := scripted(append(tc.replies, answer("多请求了一轮"))...)
			req := example(t)
			req.Limits.MaxTurns = tc.maxTurns
			s, err := r.start(req)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.wantErr == context.Canceled {
				cancel()
			}
			text, err := yourLoop(ctx, s)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("期望错误 %v，实际 %v", tc.wantErr, err)
			}
			if (err == nil && text != "完成") || (err != nil && text != "") {
				t.Fatalf("返回的文本不对 %q", text)
			}
			if m.Remaining() != 1 || reader.reads+reader.scrapes != tc.reads {
				t.Fatalf("期望 %d 轮、%d 次读取，实际 %d 轮、%d 次读取", len(tc.replies), tc.reads, len(m.Requests()), reader.reads+reader.scrapes)
			}
			for i, req := range m.Requests() {
				t.Logf("第 %d/%d 轮，历史消息 %d 条，可用工具 %d 个", i+1, s.limits.MaxTurns, len(req.Messages), len(req.Tools))
				if i+1 == s.limits.MaxTurns && len(req.Tools) != 0 {
					t.Fatal("最后一轮仍然提供了工具")
				}
				if len(req.Messages) != 1+2*i {
					t.Fatalf("第 %d 轮没有完整保留历史", i+1)
				}
			}
			t.Logf("停止原因 %s，实际读取 %d 次，保留证据 %d 份", reason(err), reader.reads+reader.scrapes, len(s.gate.book.items))
			if tc.wantErr == errLimit && len(s.gate.book.items) != tc.reads {
				t.Fatal("达到轮次上限时应保留之前的证据")
			}
		})
	}
}
