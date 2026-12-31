package adkrun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/adk/v2/session"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

var (
	shop = ops.Target{Environment: "demo", App: "shop"}
	blog = ops.Target{Environment: "demo", App: "blog"}
)

func permit(user string, target ops.Target) bool {
	return user == "kael" || (user == "alice" && target == blog)
}

func create(t *testing.T, s *Tasks, key TaskKey, target ops.Target) {
	t.Helper()
	if err := s.Create(t.Context(), key, target, 15*time.Minute); err != nil {
		t.Fatal(err)
	}
}

func TestTaskHistoryAndStateIsolation(t *testing.T) {
	reader, _ := fixture(t)
	m := fake.New(done("商城私有回答"), done("博客私有回答"), done("另一个人的回答"), done("已跟进"))
	s := NewTasks(m, "offline", reader, permit)
	keys := []TaskKey{{"kael", "api"}, {"kael", "logs"}, {"alice", "api"}}
	for i, key := range keys {
		target := blog
		if i == 0 {
			target = shop
		}
		create(t, s, key, target)
		if _, err := s.Ask(t.Context(), key, fmt.Sprintf("问题%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Ask(t.Context(), keys[0], "继续"); err != nil {
		t.Fatal(err)
	}
	calls := m.Requests()
	if len(calls) != 4 {
		t.Fatal("模型调用次数", len(calls))
	}
	for _, req := range calls[:3] {
		task, history := modelInput(t, req)
		if len(history) != 1 || task.Goal != "" || task.GoalTurn != 0 || len(task.Observations) != 0 {
			t.Fatal("新用户或新任务收到了其他历史", req.Messages)
		}
	}
	want := []agent.Message{{Role: agent.RoleUser, Content: "问题0"}, {Role: agent.RoleAssistant, Content: "商城私有回答"}, {Role: agent.RoleUser, Content: "继续"}}
	task, history := modelInput(t, calls[3])
	if !reflect.DeepEqual(history, want) || task.Goal != "问题0" || task.GoalTurn != 1 {
		t.Fatal("同一任务的上下文不完整", calls[3].Messages)
	}
	for i, key := range keys {
		st, err := s.State(t.Context(), key)
		if err != nil || st.Turns != []int{2, 1, 1}[i] || st.Target != []string{"demo/shop", "demo/blog", "demo/blog"}[i] {
			t.Fatal(st, err)
		}
	}
}

// 模拟相隔一分钟的两次查询。绑定范围的时间和读到的错误数都发生了变化。
type changingReader struct {
	*countedReader
	minutes       int
	revisionDelta int
}

func (r *changingReader) Bind(ctx context.Context, target ops.Target, window time.Duration) (ops.Scope, error) {
	scope, err := r.countedReader.Bind(ctx, target, window)
	scope.StartUTC = scope.StartUTC.Add(time.Duration(r.minutes) * time.Minute)
	scope.EndUTC = scope.EndUTC.Add(time.Duration(r.minutes) * time.Minute)
	scope.Revision += r.revisionDelta
	return scope, err
}

func (r *changingReader) Overview(_ context.Context, scope ops.Scope) (ops.Overview, error) {
	r.reads++
	return ops.Overview{Scope: scope, API: ops.Counts{Requests: 200, Errors5xx: 5 - r.minutes*5}}, nil
}

func TestFollowUpUsesFreshScopeAndEvidence(t *testing.T) {
	base, _ := fixture(t)
	reader := &changingReader{countedReader: base}
	query := ask(call("c1", "http_overview"))
	m := fake.New(query, done("上次 5 次"), query, done("本次 0 次"))
	s := NewTasks(m, "offline", reader, permit)
	key := TaskKey{"kael", "check"}
	create(t, s, key, shop)
	for i, q := range []string{"查 5xx", "现在呢？"} {
		reader.minutes = i
		got, err := s.Ask(t.Context(), key, q)
		if err != nil || len(got.Evidence) != 1 || got.Usage.ModelCalls != 2 || got.Usage.ToolCalls != 1 || got.Usage.CacheHits != 0 {
			t.Fatal(got, err)
		}
		var data ops.Overview
		if err = json.Unmarshal(got.Evidence[0].Data, &data); err != nil || data.API.Errors5xx != []int{5, 0}[i] || data.Scope.EndUTC.Minute() != 15+i {
			t.Fatal(data, err)
		}
	}
	calls := m.Requests()
	if reader.reads != 2 || len(calls) != 4 {
		t.Fatalf("读取 %d 次，历史或调用次数不符合预期，模型调用 %d 次", reader.reads, len(calls))
	}
	before, old := modelInput(t, calls[2])
	after, latest := modelInput(t, calls[3])
	if len(old) != 3 || len(latest) != 5 || !reflect.DeepEqual(before, after) || len(before.Observations) != 1 || before.Observations[0].EndUTC.Minute() != 15 {
		t.Fatal("旧观测在本次请求中应保持历史窗口", before, after)
	}
	if latest[1].Content != "上次 5 次" || latest[2].Content != "现在呢？" || len(latest[3].ToolCalls) != 1 ||
		latest[3].ToolCalls[0].ID != "c1" || latest[4].ToolResult == nil || latest[4].ToolResult.ToolCallID != "c1" {
		t.Fatal("模型侧必须保持本轮原始 ID", latest)
	}
	reader.revisionDelta = 1
	if _, err := s.Ask(t.Context(), key, "继续"); !errors.Is(err, ErrTaskUnavailable) || reader.reads != 2 {
		t.Fatal("清单已经变更，不能沿用旧任务", err)
	}
}

func TestTaskStateCannotRedirectReads(t *testing.T) {
	reader, _ := fixture(t)
	m := fake.New(done("不应发送"))
	s := NewTasks(m, "offline", reader, permit)
	key := TaskKey{"kael", "api"}
	create(t, s, key, shop)
	ctx := t.Context()
	resp, err := s.sessions.Get(ctx, &session.GetRequest{AppName: appName, UserID: key.UserID, SessionID: key.TaskID})
	if err != nil {
		t.Fatal(err)
	}
	event := session.NewEvent(ctx, "changed")
	event.Actions.StateDelta = map[string]any{"target": "demo/blog"}
	if err := s.sessions.AppendEvent(ctx, resp.Session, event); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ask(ctx, key, "查 5xx"); !errors.Is(err, ErrTaskUnavailable) || m.Remaining() != 1 {
		t.Fatal("不能由对话状态修改宿主绑定", err)
	}
}

func TestTaskAccessAndBinding(t *testing.T) {
	reader, _ := fixture(t)
	allowed := true
	m := fake.New(done("未授权请求不应到达模型"))
	s := NewTasks(m, "offline", reader, func(user string, t ops.Target) bool { return allowed && permit(user, t) })
	key := TaskKey{"kael", "api"}
	create(t, s, key, shop)
	if err := s.Create(t.Context(), key, blog, 15*time.Minute); err == nil {
		t.Fatal("任务不能换绑")
	}
	if err := s.Create(t.Context(), TaskKey{"alice", "api"}, shop, 15*time.Minute); err == nil {
		t.Fatal("Alice 无权读取商城")
	}
	if _, err := s.Ask(t.Context(), TaskKey{"alice", "api"}, "继续"); err == nil {
		t.Fatal("不应该跨用户打开会话")
	}
	if err := s.Create(t.Context(), TaskKey{"kael", ""}, blog, 15*time.Minute); err == nil {
		t.Fatal("任务名不能为空")
	}
	allowed = false
	if _, err := s.State(t.Context(), key); err == nil {
		t.Fatal("撤权后不能读状态")
	}
	if _, err := s.Ask(t.Context(), key, "继续"); err == nil {
		t.Fatal("撤权后不能续问")
	}
	if reader.reads != 0 || m.Remaining() != 1 {
		t.Fatal("拒绝之前有外部调用")
	}
}

type modelFunc func(context.Context, agent.CompletionRequest) (agent.CompletionResponse, error)

func (f modelFunc) Complete(ctx context.Context, req agent.CompletionRequest) (agent.CompletionResponse, error) {
	return f(ctx, req)
}

func TestTaskRevokedDuringModelCall(t *testing.T) {
	for _, name := range []string{"http_overview", "scrape_status"} {
		t.Run(name, func(t *testing.T) {
			reader, _ := fixture(t)
			var revoked atomic.Bool
			m := modelFunc(func(context.Context, agent.CompletionRequest) (agent.CompletionResponse, error) {
				revoked.Store(true)
				return ask(call("c1", name)).Response, nil
			})
			s := NewTasks(m, "offline", reader, func(string, ops.Target) bool { return !revoked.Load() })
			key := TaskKey{"kael", "api"}
			create(t, s, key, shop)
			got, err := s.Ask(t.Context(), key, "查指标")
			if err == nil || !revoked.Load() || reader.reads != 0 || len(got.Evidence) != 0 {
				t.Fatal(got, err, reader.reads)
			}
		})
	}
}

func TestConcurrentTasksAndCancellation(t *testing.T) {
	start := make(chan struct{})
	m := modelFunc(func(ctx context.Context, req agent.CompletionRequest) (agent.CompletionResponse, error) {
		if req.Messages[len(req.Messages)-1].Content == "等待" {
			close(start)
			<-ctx.Done()
			return agent.CompletionResponse{}, ctx.Err()
		}
		if len(req.Messages) != 3 || req.Messages[1].Content != "{}" {
			return agent.CompletionResponse{}, errors.New("混入其他任务或未完成的问答")
		}
		return done("独立完成").Response, nil
	})
	reader, _ := fixture(t)
	s := NewTasks(m, "offline", reader, permit)
	a, b := TaskKey{"kael", "a"}, TaskKey{"kael", "b"}
	create(t, s, a, shop)
	create(t, s, b, blog)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	finished := make(chan error, 1)
	go func() { _, err := s.Ask(ctx, a, "等待"); finished <- err }()
	select {
	case <-start:
	case <-time.After(5 * time.Second):
		t.Fatal("未开始执行")
	}
	limit, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	if _, err := s.Ask(limit, a, "重复"); !errors.Is(err, ErrTaskBusy) {
		t.Fatal(err)
	}
	if got, err := s.Ask(limit, b, "博客"); err != nil || got.Proposal != "独立完成" {
		t.Fatal(got, err)
	}
	cancel()
	select {
	case err := <-finished:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-limit.Done():
		t.Fatal("取消未生效")
	}
	if _, err := s.Ask(limit, a, "重新开始"); err != nil {
		t.Fatal(err)
	}
	if st, err := s.State(limit, a); err != nil || st.Turns != 2 {
		t.Fatal("中断的提问计数，被拒绝的提问不计数", st, err)
	}
}
