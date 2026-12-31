package protocols

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"net/http"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2aclient/agentcard"

	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
)

var errTask = errors.New("invalid AgentForge task or artifact")

// Discover 固定到本机同一端口。拒绝文件、跳转和卡片另行指定的服务地址。
func Discover(ctx context.Context, base string) (*a2a.AgentCard, *a2aclient.Client, error) {
	if !localBase(base) {
		return nil, nil, ErrLocalOnly
	}
	httpClient := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return ErrLocalOnly }}
	card, err := agentcard.NewResolver(httpClient).Resolve(ctx, base)
	if err != nil {
		return nil, nil, err
	}
	if card == nil || len(card.SupportedInterfaces) != 1 {
		return nil, nil, errTask
	}
	endpoint := card.SupportedInterfaces[0]
	if endpoint == nil || endpoint.URL != base+"/invoke" || endpoint.ProtocolBinding != a2a.TransportProtocolJSONRPC || endpoint.ProtocolVersion != a2a.Version {
		return nil, nil, ErrLocalOnly
	}
	client, err := a2aclient.NewFromCard(ctx, card, a2aclient.WithJSONRPCTransport(httpClient))
	return card, client, err
}

func Submit(ctx context.Context, client *a2aclient.Client, goal inv.Goal) (*a2a.Task, error) {
	if goal != inv.Login && goal != inv.Backup {
		return nil, errTask
	}
	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(string(goal)))
	result, err := client.SendMessage(ctx, &a2a.SendMessageRequest{Message: msg, Config: &a2a.SendMessageConfig{ReturnImmediately: true}})
	if err != nil {
		return nil, err
	}
	task, ok := result.(*a2a.Task)
	if !ok || task == nil || task.ID == "" || task.ContextID == "" {
		return nil, errTask
	}
	return task, nil
}

// Wait 只轮询已知的任务，不重新发送原请求。客户端超时与取消远端任务是两件事。
func Wait(ctx context.Context, client *a2aclient.Client, id a2a.TaskID) (*a2a.Task, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for delay := 10 * time.Millisecond; ; delay = min(2*delay, 500*time.Millisecond) {
		task, err := client.GetTask(ctx, &a2a.GetTaskRequest{ID: id})
		if err != nil {
			return nil, err
		}
		if task == nil || task.ID != id {
			return nil, errTask
		}
		if task.Status.State.Terminal() {
			return task, nil
		}
		if task.Status.State != a2a.TaskStateSubmitted && task.Status.State != a2a.TaskStateWorking {
			return nil, errTask
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
}

func ReadReport(task *a2a.Task) (Artifact, error) {
	var report Artifact
	if task == nil || task.Status.State != a2a.TaskStateCompleted || len(task.Artifacts) != 1 || task.Artifacts[0] == nil {
		return report, errTask
	}
	parts := task.Artifacts[0].Parts
	if len(parts) != 1 || parts[0] == nil || parts[0].Data() == nil {
		return report, errTask
	}
	data, err := json.Marshal(parts[0].Data())
	if err != nil || len(data) > 32<<10 || jsonv2.Unmarshal(data, &report, jsonv2.RejectUnknownMembers(true)) != nil || !report.validFor(task.ID) {
		return Artifact{}, errTask
	}
	return report, nil
}

// 先核对任务边界，再独立复算整份报告，包含结论和下一步建议。
func (r Artifact) validFor(id a2a.TaskID) bool {
	return id != "" && r.TaskID == id && (r.Target == "demo/shop" || r.Target == "demo/blog") &&
		!r.StartUTC.IsZero() && r.EndUTC.Sub(r.StartUTC) == 15*time.Minute &&
		inv.VerifyReadings(r.Goal, r.Readings, r.Facts, r.Conclusion)
}
