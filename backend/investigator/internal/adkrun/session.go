package adkrun

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/adk/v2/session"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/memory"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/vectorstore"
)

// TaskKey 由宿主提供，UserID 来自当前身份，不能从模型的参数中取得。
type TaskKey struct{ UserID, TaskID string }
type TaskState struct {
	Target, Service string
	Window          time.Duration
	Turns           int // 已接受的提问数，包含后续中断的提问。
}

type TaskReader interface {
	investigation.MetricsReader
	Bind(context.Context, ops.Target, time.Duration) (ops.Scope, error)
}

var (
	ErrTaskBusy        = errors.New("同一任务正在执行，请稍后再试")
	ErrTaskUnavailable = errors.New("任务不可用或无权访问")
)

// 业务授权绑定与 ADK 对话状态分开保存。状态中的 target 不能重定向工具。
type task struct {
	active      sync.Mutex
	target      ops.Target
	window      time.Duration
	scope       ops.Scope
	background  TaskContext // 受 active 保护，只有成功完成的问答才能更新
	memory      summaryState
	completedAt time.Time
	shared      []indexedFact // 跨任务读取，由 Tasks.mu 保护
}

// 内存和持久化模式使用相同的绑定、权限与执行逻辑。
type taskHost struct {
	model      agent.LLMProvider
	name       string
	reader     TaskReader
	allow      func(string, ops.Target) bool
	summary    SummaryOptions
	embedder   memory.Embedder
	projection vectorstore.Projection
}

// Tasks 在一个进程内复用 ADK 会话。不同任务可并发，调用方提供并发安全的依赖。
type Tasks struct {
	taskHost
	sessions session.Service
	mu       sync.Mutex
	tasks    map[TaskKey]*task
}

func newTaskHost(model agent.LLMProvider, name string, reader TaskReader, allow func(string, ops.Target) bool, opts []TaskOption) taskHost {
	h := taskHost{model: model, name: name, reader: reader, allow: allow, embedder: memory.Metrics{}}
	for _, opt := range opts {
		opt(&h)
	}
	return h
}

func NewTasks(model agent.LLMProvider, name string, reader TaskReader, allow func(string, ops.Target) bool, opts ...TaskOption) *Tasks {
	return &Tasks{taskHost: newTaskHost(model, name, reader, allow, opts), sessions: session.InMemoryService(), tasks: make(map[TaskKey]*task)}
}

func (s taskHost) bind(ctx context.Context, key TaskKey, target ops.Target, window time.Duration) (ops.Scope, error) {
	if err := ctx.Err(); err != nil {
		return ops.Scope{}, err
	}
	if strings.TrimSpace(key.UserID) == "" || !ops.ValidResourceName(key.TaskID) || window <= 0 ||
		s.allow == nil || s.reader == nil || !s.allow(key.UserID, target) {
		return ops.Scope{}, ErrTaskUnavailable
	}
	scope, err := s.reader.Bind(ctx, target, window)
	if err != nil {
		return ops.Scope{}, err
	}
	if scope.Target != target.Environment+"/"+target.App || scope.EndUTC.Sub(scope.StartUTC) != window {
		return ops.Scope{}, ErrTaskUnavailable
	}
	return scope, nil
}

func sessionRequest(key TaskKey, scope ops.Scope, turns int) *session.CreateRequest {
	return &session.CreateRequest{
		AppName: appName, UserID: key.UserID, SessionID: key.TaskID,
		State: map[string]any{"target": scope.Target, "service": scope.Service, "window": scope.EndUTC.Sub(scope.StartUTC).String(), "turns": turns},
	}
}

func (s *Tasks) Create(ctx context.Context, key TaskKey, target ops.Target, window time.Duration) error {
	scope, err := s.bind(ctx, key, target, window)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.tasks[key]; exists {
		return errors.New("任务名已存在，请切换任务或使用新名称")
	}
	_, err = s.sessions.Create(ctx, sessionRequest(key, scope, 0))
	if err != nil {
		return err
	}
	s.tasks[key] = &task{target: target, window: window, scope: scope.Clone()}
	return nil
}

func (s *Tasks) lookup(ctx context.Context, key TaskKey) (*task, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	task := s.tasks[key]
	s.mu.Unlock()
	if task == nil || !s.allow(key.UserID, task.target) {
		return nil, ErrTaskUnavailable
	}
	return task, nil
}

func (s *Tasks) State(ctx context.Context, key TaskKey) (TaskState, error) {
	t, err := s.lookup(ctx, key)
	if err != nil {
		return TaskState{}, err
	}
	return s.state(ctx, key, t)
}

func (s *Tasks) state(ctx context.Context, key TaskKey, t *task) (TaskState, error) {
	resp, err := s.sessions.Get(ctx, &session.GetRequest{AppName: appName, UserID: key.UserID, SessionID: key.TaskID, ExcludeEvents: true})
	if err != nil {
		return TaskState{}, err
	}
	state := resp.Session.State()
	target, _ := state.Get("target")
	service, _ := state.Get("service")
	window, _ := state.Get("window")
	n, _ := state.Get("turns")
	turns, ok := n.(int)
	if !ok || target != t.scope.Target || service != t.scope.Service || window != t.window.String() {
		return TaskState{}, ErrTaskUnavailable
	}
	return TaskState{Target: t.scope.Target, Service: t.scope.Service, Window: t.window, Turns: turns}, nil
}

func (s *Tasks) Ask(ctx context.Context, key TaskKey, question string) (investigation.Result, error) {
	var empty investigation.Result
	if !investigation.ValidQuestion(question) {
		return investigation.Result{StopReason: "invalid_request"}, errors.New("提问不能为空或超过 2000 字")
	}
	t, err := s.lookup(ctx, key)
	if err != nil {
		return empty, err
	}
	if !t.active.TryLock() {
		return empty, ErrTaskBusy
	}
	defer t.active.Unlock()

	state, err := s.state(ctx, key, t)
	if err != nil {
		return empty, err
	}
	scope, err := s.refresh(ctx, key, t.target, t.scope)
	if err != nil {
		return empty, err
	}
	background := t.background
	background.Memories, err = s.retrieve(ctx, key, scope, question)
	if err != nil {
		return empty, err
	}
	r := s.runner(key, t.target)
	r.plan = &summaryPlan{summaryState: t.memory, settings: s.summary}
	record := conversationTurn{Question: question}
	r.OnEvent = record.observe
	req := investigation.Request{Question: question, Scope: scope}
	turn := state.Turns + 1
	got, err := r.invoke(ctx, req, assemble(s.sessions, false), key, turn, background)
	if err != nil {
		return got, err
	}
	if !s.allow(key.UserID, t.target) {
		return empty, ErrTaskUnavailable
	}
	record.Question, record.Answer = safePair(question, got.Proposal)
	if t.background.GoalTurn == 0 {
		t.background.setGoal(turn, record.Question)
	}
	t.memory = r.plan.summaryState
	input := record.summaryTurn(turn, scope)
	t.memory.pending = append(t.memory.pending, input)
	t.completedAt = time.Now()
	if past := input.Facts; len(past) > 0 {
		t.background.Observations = past
	}
	return got, nil
}

func (s taskHost) refresh(ctx context.Context, key TaskKey, target ops.Target, original ops.Scope) (ops.Scope, error) {
	// 允许时间窗口向前滚动。原任务的服务、版本或成员发生变化时要求新建任务。
	scope, err := s.bind(ctx, key, target, original.EndUTC.Sub(original.StartUTC))
	if err != nil {
		return ops.Scope{}, err
	}
	if !sameBinding(scope, original) {
		return ops.Scope{}, ErrTaskUnavailable
	}
	return scope, nil
}

func sameBinding(a, b ops.Scope) bool {
	return a.Target == b.Target && a.Service == b.Service && a.Revision == b.Revision &&
		slices.Equal(a.InstanceIDs, b.InstanceIDs) && slices.Equal(a.GatewayIDs, b.GatewayIDs) &&
		a.EndUTC.Sub(a.StartUTC) == b.EndUTC.Sub(b.StartUTC)
}

func (s taskHost) runner(key TaskKey, target ops.Target) Runner {
	return Runner{Model: s.model, ModelName: s.name, Reader: authorizedReader{s.reader, func() bool { return s.allow(key.UserID, target) }}}
}

// 发出模型请求后权限也可能被撤销，读取前再检查一次。
type authorizedReader struct {
	reader  investigation.MetricsReader
	allowed func() bool
}

func (r authorizedReader) Overview(ctx context.Context, scope ops.Scope) (ops.Overview, error) {
	if !r.allowed() {
		return ops.Overview{}, ErrTaskUnavailable
	}
	return r.reader.Overview(ctx, scope)
}

func (r authorizedReader) Scrape(ctx context.Context, scope ops.Scope) (ops.Coverage, error) {
	if !r.allowed() {
		return ops.Coverage{}, ErrTaskUnavailable
	}
	return r.reader.Scrape(ctx, scope)
}
