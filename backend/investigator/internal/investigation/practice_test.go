package investigation

import (
	"context"
	"errors"
	"flag"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
)

var practice = flag.Bool("practice", false, "验收你写的 L3 循环")

// 只改这个函数。s.next 负责请求一轮，s.observe 负责执行并将申请和结果写回历史。
// 两个方法都可能返回错误，出错就立即返回空字符串和该错误。
func yourLoop(ctx context.Context, s *session) (string, error) {
	// 1. 调用 s.next(ctx)，检查 err。根据 reply.FinishReason 分支。
	//    agent.FinishReasonStop 时返回 reply.Message.Content 和 nil。
	// 2. 用 for 包围请求和分支。agent.FinishReasonToolCalls 时调用
	//    s.observe(ctx, reply.Message)，成功后进入下一轮。
	// 3. agent.FinishReasonLength 返回 errLength，未知原因返回 errResponse。
	return "", errors.New("请完成 yourLoop")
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
				if len(req.Messages) != 1+2*i {
					t.Fatalf("第 %d 轮没有完整保留历史", i+1)
				}
			}
		})
	}
}
