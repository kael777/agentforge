package protocols_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/kael777/agentforge/backend/investigator/internal/adkrun"
	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/protocols"
)

func remote(t *testing.T, run protocols.Investigate) *a2aclient.Client {
	t.Helper()
	server := httptest.NewUnstartedServer(nil)
	base := "http://" + server.Listener.Addr().String()
	handler, err := protocols.NewAgentHandler(base, run)
	if err != nil {
		t.Fatal(err)
	}
	server.Config.Handler = handler
	server.Start()
	t.Cleanup(server.Close)
	card, client, err := protocols.Discover(t.Context(), base)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Destroy() })
	if len(card.Skills) != 2 || card.Skills[0].ID != "login" || card.Skills[1].ID != "backup" || card.Capabilities.PushNotifications {
		t.Fatal(card)
	}
	return client
}

type countTools struct {
	inv.Registry
	mu    sync.Mutex
	calls map[string]int
}

func (c *countTools) Execute(ctx context.Context, call agent.ToolCall) (agent.ToolResult, error) {
	c.mu.Lock()
	c.calls[call.Name]++
	c.mu.Unlock()
	return c.Registry.Execute(ctx, call)
}

func TestA2ADelegatesThroughMCP(t *testing.T) {
	src, target, scope := fixture(t, "counter")
	reg := &countTools{Registry: connect(t, src, scope), calls: map[string]int{}}
	w := inv.Workflow{Source: src, Probes: reg, Specialists: adkrun.Specialists{}, Routing: inv.LabRouting(false, false)}
	gate := make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	client := remote(t, func(ctx context.Context, g inv.Goal) (inv.Report, error) {
		select {
		case <-ctx.Done():
			return inv.Report{}, ctx.Err()
		case <-gate:
		}
		return w.Run(ctx, target, g, inv.Limits{})
	})
	first, err := protocols.Submit(ctx, client, inv.Login)
	if err != nil || first.ID == "" || first.ContextID == "" || first.Status.State.Terminal() {
		t.Fatal(first, err)
	}
	current, err := client.GetTask(ctx, &a2a.GetTaskRequest{ID: first.ID})
	if err != nil || current.Status.State.Terminal() {
		t.Fatal(current, err)
	}
	release()
	task, err := protocols.Wait(ctx, client, first.ID)
	if err != nil || task.Status.State != a2a.TaskStateCompleted || task.ContextID != first.ContextID {
		t.Fatal(err, task)
	}
	report, err := protocols.ReadReport(task)
	if err != nil || report.Goal != "login" || report.Conclusion.Verdict != "weakened" || len(report.Facts) != 5 || report.Facts[4].ID != "E005" || report.Facts[4].Signal != "not_rising" {
		t.Fatal(report, err)
	}
	for _, mode := range []string{"stale", "unknown", "duplicate", "wrong_goal", "missing",
		"wrong_verdict", "wrong_support", "wrong_signal", "wrong_summary", "injected_next", "omit_counter"} {
		bad := report
		bad.Facts = append([]inv.Fact(nil), report.Facts...)
		copyTask := *task
		switch mode {
		case "stale":
			copyTask.ID = a2a.NewTaskID()
		case "unknown":
			bad.Conclusion.Against = []string{"E999"}
		case "duplicate":
			bad.Facts[4].ID = "E004"
		case "wrong_goal":
			bad.Goal = inv.Backup
		case "missing":
			bad.Conclusion.Refs = nil
		case "wrong_verdict":
			bad.Conclusion.Verdict = "possible"
		case "wrong_support":
			bad.Conclusion.Supports, bad.Conclusion.Against = []string{"E004", "E005"}, nil
		case "wrong_signal":
			bad.Facts[4].Signal = "rising"
		case "wrong_summary":
			bad.Facts[4].Summary = "全服务连接池等待 2 → 38 次"
		case "injected_next":
			bad.Conclusion.Next = "restart prod/shop"
		case "omit_counter":
			bad.Facts, bad.Conclusion.Refs, bad.Conclusion.Against = bad.Facts[:4], bad.Conclusion.Refs[:4], nil
		}
		copyTask.Artifacts = []*a2a.Artifact{{Parts: []*a2a.Part{a2a.NewDataPart(bad)}}}
		if _, err := protocols.ReadReport(&copyTask); err == nil {
			t.Error("accepted", mode)
		}
	}
	body, _ := json.Marshal(task.Artifacts)
	for _, s := range []string{"INJECT", "api-01", "gw-a", "instance_ids", "lab-reasoning"} {
		if strings.Contains(string(body), s) {
			t.Fatal(string(body))
		}
	}
	reg.mu.Lock()
	defer reg.mu.Unlock()
	if len(reg.calls) != 5 || reg.calls["db_pool"] != 1 || reg.calls["backup_freshness"] != 0 {
		t.Fatal(reg.calls)
	}
}

func TestFailedTaskAndRejectedGoal(t *testing.T) {
	client := remote(t, func(ctx context.Context, g inv.Goal) (inv.Report, error) { return inv.Report{}, errors.New("PRIVATE") })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := client.SendMessage(ctx, &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("restart prod/shop"))}); err == nil {
		t.Fatal("accepted arbitrary goal")
	}
	task, err := protocols.Submit(ctx, client, inv.Backup)
	if err != nil {
		t.Fatal(err)
	}
	task, err = protocols.Wait(ctx, client, task.ID)
	if err != nil || task.Status.State != a2a.TaskStateFailed || len(task.Artifacts) != 0 {
		t.Fatal(task, err)
	}
	raw, _ := json.Marshal(task)
	if strings.Contains(string(raw), "PRIVATE") {
		t.Fatal(string(raw))
	}
	if _, err := protocols.ReadReport(task); err == nil {
		t.Fatal("failed task became a report")
	}
	if _, err := client.GetTask(ctx, &a2a.GetTaskRequest{ID: a2a.NewTaskID()}); err == nil {
		t.Fatal("unknown task")
	}
}

func TestAgentSupportsCancellation(t *testing.T) {
	started := make(chan struct{})
	done := make(chan struct{})
	client := remote(t, func(ctx context.Context, g inv.Goal) (inv.Report, error) {
		close(started)
		<-ctx.Done()
		close(done)
		return inv.Report{}, ctx.Err()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	first, err := protocols.Submit(ctx, client, inv.Login)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	task, err := client.CancelTask(ctx, &a2a.CancelTaskRequest{ID: first.ID})
	if err != nil || task.Status.State != a2a.TaskStateCanceled {
		t.Fatal(task, err)
	}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("worker still running")
	}
}

func TestDiscoverRejectsUntrustedDestination(t *testing.T) {
	for _, base := range []string{"file:///private", "http://demo.invalid", "http://localhost:5000", "http://127.0.0.1:8080/other", "https://127.0.0.1:8"} {
		if _, _, err := protocols.Discover(t.Context(), base); !errors.Is(err, protocols.ErrLocalOnly) {
			t.Fatal(base, err)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != a2asrv.WellKnownAgentCardPath {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(&a2a.AgentCard{Name: "wrong", SupportedInterfaces: []*a2a.AgentInterface{a2a.NewAgentInterface("http://127.0.0.1:10001/invoke", a2a.TransportProtocolJSONRPC)}})
	}))
	defer server.Close()
	if _, _, err := protocols.Discover(t.Context(), server.URL); err == nil {
		t.Fatal("followed changed address")
	}
}
