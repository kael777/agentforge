package investigation

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/evidence"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

type Request struct {
	Question string
	Scope    ops.Scope
	Limits   Limits
}

type Result struct {
	Evidence   []evidence.Evidence
	Proposal   string
	Usage      Usage
	StopReason string
}

type MetricsReader interface {
	ops.HTTPReader
	ops.ScrapeReader
}

type Runner struct {
	Model     agent.LLMProvider
	ModelName string
	Reader    MetricsReader
}

func (r *Runner) Run(ctx context.Context, req Request) (Result, error) {
	s, err := r.start(req)
	if err != nil {
		return Result{StopReason: "invalid_request"}, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.limits.Timeout)
	defer cancel()

	proposal, err := s.loop(ctx)
	// 取消、超时或协议错误时也保留先前已确认的观测。
	s.usage.ToolCalls = s.gate.calls
	s.usage.CacheHits = s.gate.cacheHits
	return Result{Proposal: proposal, Evidence: s.gate.book.items, Usage: s.usage, StopReason: reason(err)}, err
}

// loop 只做控制流。每一次继续都必须先收到一条完整的工具结果。
func (s *session) loop(ctx context.Context) (string, error) {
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
		case agent.FinishReasonLength:
			return "", errLength
		default:
			return "", errResponse
		}
	}
}

// 每次 Run 创建独立状态，不能在不同应用或调查之间共用历史与缓存。
type session struct {
	model   agent.LLMProvider
	request agent.CompletionRequest
	limits  Limits
	usage   Usage
	gate    *Gate
}

func (r *Runner) start(req Request) (*session, error) {
	if r.Model == nil || r.Reader == nil || strings.TrimSpace(r.ModelName) == "" ||
		strings.TrimSpace(req.Question) == "" || utf8.RuneCountInString(req.Question) > 2000 ||
		req.Scope.Target == "" || req.Scope.Service == "" || !req.Scope.StartUTC.Before(req.Scope.EndUTC) {
		return nil, errors.New("invalid investigation input")
	}
	gate, err := NewGate(req.Scope, r.Reader, req.Limits)
	if err != nil {
		return nil, err
	}
	return &session{
		model: r.Model, gate: gate, limits: gate.limits,
		request: agent.CompletionRequest{
			Model: r.ModelName, MaxOutputTokens: 1024, Tools: gate.Definitions(),
			Messages: []agent.Message{{Role: agent.RoleUser, Content: req.Question}},
		},
	}, nil
}

func (s *session) next(ctx context.Context) (agent.CompletionResponse, error) {
	retry := false
	for {
		reply, err := s.completeOnce(ctx, retry)
		if ctx.Err() != nil {
			return agent.CompletionResponse{}, ctx.Err()
		}
		// 只重试单次模型请求超时。预算耗尽时保留原始超时原因。
		if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || !s.usage.canRequest(s.limits, true) {
			return reply, err
		}

		// 整次调查第一次重试前等 100ms，第二次等 200ms。等待期间不占下一次名额。
		delay := 100 * time.Millisecond << s.usage.ModelRetries
		select {
		case <-ctx.Done():
			return agent.CompletionResponse{}, ctx.Err()
		case <-time.After(delay):
			retry = true
		}
	}
}

// 每次尝试都从调查的父 context 派生新超时，调用结束立即释放本次计时器。
func (s *session) completeOnce(ctx context.Context, retry bool) (agent.CompletionResponse, error) {
	var empty agent.CompletionResponse
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if err := s.usage.reserveModel(s.limits, retry); err != nil {
		return empty, err
	}
	if s.usage.ModelCalls == s.limits.MaxTurns {
		s.request.Tools = nil
	}
	ctx, cancel := context.WithTimeout(ctx, s.limits.ModelTimeout)
	defer cancel()
	reply, err := s.model.Complete(ctx, s.request)
	s.usage.record(reply)
	if ctx.Err() != nil {
		return empty, ctx.Err()
	}
	if err != nil {
		return empty, err
	}
	msg := reply.Message
	if msg.Role != agent.RoleAssistant || msg.ToolResult != nil {
		return empty, errResponse
	}
	if reply.FinishReason == agent.FinishReasonStop && (len(msg.ToolCalls) != 0 || strings.TrimSpace(msg.Content) == "") {
		return empty, errResponse
	}
	return reply, nil
}

func (s *session) observe(ctx context.Context, msg agent.Message) error {
	// 即使模型无视最后一轮的空工具列表，也不能执行。先检查整轮再取下标。
	if s.usage.ModelCalls >= s.limits.MaxTurns {
		return errLimit
	}
	if len(msg.ToolCalls) != 1 {
		return errResponse
	}
	result, err := s.gate.Execute(ctx, msg.ToolCalls[0])
	if err != nil {
		return err
	}
	s.request.Messages, err = AppendResult(s.request.Messages, msg, result)
	return err
}

type stopError string

func (e stopError) Error() string { return string(e) }

const (
	errLimit       stopError = "limit"
	errResponse    stopError = "invalid_response"
	errLength      stopError = "length"
	errRepeatID    stopError = "repeated_id"
	errRepeatQuery stopError = "repeated_query"
	errTool        stopError = "tool_error"
)

func reason(err error) string {
	var why stopError
	switch {
	case err == nil:
		return "stop"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.As(err, &why):
		return string(why)
	default:
		return "model_error"
	}
}
