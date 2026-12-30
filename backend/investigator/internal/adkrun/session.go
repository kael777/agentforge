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
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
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
	active sync.Mutex
	target ops.Target
	window time.Duration
	scope  ops.Scope
}

// Tasks 在一个进程内复用 ADK 会话。不同任务可并发，调用方提供并发安全的依赖。
type Tasks struct {
	sessions session.Service
	model    agent.LLMProvider
	name     string
	reader   TaskReader
	allow    func(string, ops.Target) bool
	mu       sync.Mutex
	tasks    map[TaskKey]*task
}

func NewTasks(model agent.LLMProvider, name string, reader TaskReader, allow func(string, ops.Target) bool) *Tasks {
	return &Tasks{sessions: session.InMemoryService(), model: model, name: name, reader: reader, allow: allow, tasks: make(map[TaskKey]*task)}
}

func (s *Tasks) Create(ctx context.Context, key TaskKey, target ops.Target, window time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(key.UserID) == "" || !ops.ValidResourceName(key.TaskID) || window <= 0 ||
		s.allow == nil || s.reader == nil || !s.allow(key.UserID, target) {
		return ErrTaskUnavailable
	}
	scope, err := s.reader.Bind(ctx, target, window)
	if err != nil {
		return err
	}
	if scope.Target != target.Environment+"/"+target.App || scope.EndUTC.Sub(scope.StartUTC) != window {
		return ErrTaskUnavailable
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.tasks[key]; exists {
		return errors.New("任务名已存在，请切换任务或使用新名称")
	}
	_, err = s.sessions.Create(ctx, &session.CreateRequest{
		AppName: appName, UserID: key.UserID, SessionID: key.TaskID,
		State: map[string]any{"target": scope.Target, "service": scope.Service, "window": window.String(), "turns": 0},
	})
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
	t, err := s.lookup(ctx, key)
	if err != nil {
		return empty, err
	}
	if !t.active.TryLock() {
		return empty, ErrTaskBusy
	}
	defer t.active.Unlock()

	// 允许时间窗口向前滚动。原任务的服务、版本或成员发生变化时要求新建任务。
	scope, err := s.reader.Bind(ctx, t.target, t.window)
	if err != nil {
		return empty, err
	}
	if scope.Target != t.scope.Target || scope.Service != t.scope.Service || scope.Revision != t.scope.Revision ||
		scope.EndUTC.Sub(scope.StartUTC) != t.window || !slices.Equal(scope.InstanceIDs, t.scope.InstanceIDs) ||
		!slices.Equal(scope.GatewayIDs, t.scope.GatewayIDs) {
		return empty, ErrTaskUnavailable
	}
	state, err := s.state(ctx, key, t)
	if err != nil {
		return empty, err
	}
	r := Runner{Model: s.model, ModelName: s.name, Reader: authorizedReader{s.reader, func() bool { return s.allow(key.UserID, t.target) }}}
	req := investigation.Request{Question: question, Scope: scope}
	return r.invoke(ctx, req, assemble(s.sessions, false), key, state.Turns+1)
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
