package investigation

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/evidence"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/telemetry"
	"github.com/kael777/agentforge/backend/investigator/internal/tools"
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
	return r.RunWith(ctx, req, func(ctx context.Context, s *Session) (string, error) {
		return s.loop(ctx)
	})
}

// RunWith 为手写循环和框架循环创建同样的预算、只读工具和独立账本。
func (r *Runner) RunWith(ctx context.Context, req Request, drive func(context.Context, *Session) (string, error)) (result Result, runErr error) {
	ctx, span := telemetry.Start(ctx, "loop", "")
	defer func() { span.End(result.StopReason) }()
	if drive == nil {
		return Result{StopReason: "invalid_request"}, errors.New("missing loop")
	}
	s, err := r.start(req)
	if err != nil {
		return Result{StopReason: "invalid_request"}, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.limits.Timeout)
	defer cancel()

	proposal, err := drive(ctx, s)
	// 取消、超时或协议错误时也保留先前已确认的观测。
	s.usage.ToolCalls = s.gate.calls
	s.usage.CacheHits = s.gate.cacheHits
	return Result{Proposal: proposal, Evidence: s.gate.book.items, Usage: s.usage, StopReason: reason(err)}, err
}

// loop 只做控制流。每一次继续都必须先收到一条完整的工具结果。
func (s *Session) loop(ctx context.Context) (string, error) {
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

// Session 保存一次调查的状态。各轮串行，不跨调查共用历史与缓存。
type Session struct {
	model   agent.LLMProvider
	request agent.CompletionRequest
	limits  Limits
	usage   Usage
	gate    *Gate
}

// ValidQuestion 让需要预留问次的宿主与执行层共用同一输入限制。
func ValidQuestion(question string) bool {
	return strings.TrimSpace(question) != "" && utf8.RuneCountInString(question) <= 2000
}

func (r *Runner) start(req Request) (*Session, error) {
	if r.Model == nil || r.Reader == nil || strings.TrimSpace(r.ModelName) == "" ||
		!ValidQuestion(req.Question) ||
		req.Scope.Target == "" || req.Scope.Service == "" || !req.Scope.StartUTC.Before(req.Scope.EndUTC) {
		return nil, errors.New("invalid investigation input")
	}
	gate, err := NewGate(req.Scope, r.Reader, req.Limits)
	if err != nil {
		return nil, err
	}
	return &Session{
		model: r.Model, gate: gate, limits: gate.limits,
		request: agent.CompletionRequest{
			Model: r.ModelName, MaxOutputTokens: ModelOutputTokens, Tools: gate.Definitions(),
			Messages: []agent.Message{{Role: agent.RoleUser, Content: req.Question}},
		},
	}, nil
}

// Next 从框架维护的历史请求一轮模型。分发工具之前检查整轮原始响应。
func (s *Session) Next(ctx context.Context, history []agent.Message) (agent.CompletionResponse, error) {
	s.request.Messages = history
	reply, err := s.next(ctx)
	if err != nil {
		return agent.CompletionResponse{}, err
	}
	switch reply.FinishReason {
	case agent.FinishReasonStop:
	case agent.FinishReasonToolCalls:
		if err := s.checkCall(reply.Message); err != nil {
			return agent.CompletionResponse{}, err
		}
	case agent.FinishReasonLength:
		return agent.CompletionResponse{}, errLength
	default:
		return agent.CompletionResponse{}, errResponse
	}
	return reply, nil
}

func (s *Session) Definitions() []agent.ToolDefinition { return s.gate.Definitions() }

// CompleteSummary 与调查共用调用次数和用量账本。给主模型至少留一次回答机会。
// 摘要不携带工具，不修改调查消息，不做超时重试。
func (s *Session) CompleteSummary(ctx context.Context, model agent.LLMProvider, req agent.CompletionRequest) (agent.CompletionResponse, error) {
	if err := ctx.Err(); err != nil {
		return agent.CompletionResponse{}, err
	}
	if s.usage.ModelCalls+1 >= s.limits.MaxTurns || len(req.Tools) != 0 {
		return agent.CompletionResponse{}, errLimit
	}
	if err := s.usage.reserveModel(s.limits, false); err != nil {
		return agent.CompletionResponse{}, err
	}
	reply, err := telemetry.Complete(ctx, model, req, false)
	s.usage.record(reply)
	return reply, err
}

func (s *Session) Execute(ctx context.Context, call agent.ToolCall) (agent.ToolResult, error) {
	if s.usage.ModelCalls >= s.limits.MaxTurns {
		return agent.ToolResult{}, errLimit
	}
	return s.gate.Execute(ctx, call)
}

func (s *Session) next(ctx context.Context) (agent.CompletionResponse, error) {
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
func (s *Session) completeOnce(ctx context.Context, retry bool) (agent.CompletionResponse, error) {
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
	reply, err := telemetry.Complete(ctx, s.model, s.request, retry)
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

func (s *Session) checkCall(msg agent.Message) error {
	// 即使模型无视最后一轮的空工具列表，也不能执行。先检查整轮再取下标。
	if s.usage.ModelCalls >= s.limits.MaxTurns {
		return errLimit
	}
	if len(msg.ToolCalls) != 1 {
		return errResponse
	}
	call := msg.ToolCalls[0]
	if len(call.Arguments) > maxArguments {
		return errLimit
	}
	if strings.TrimSpace(call.ID) == "" || tools.ValidateArguments(call.Arguments) != nil {
		return errResponse
	}
	if !slices.ContainsFunc(s.request.Tools, func(d agent.ToolDefinition) bool { return d.Name == call.Name }) {
		return errTool
	}
	return nil
}

func (s *Session) observe(ctx context.Context, msg agent.Message) error {
	if err := s.checkCall(msg); err != nil {
		return err
	}
	result, err := s.Execute(ctx, msg.ToolCalls[0])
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
