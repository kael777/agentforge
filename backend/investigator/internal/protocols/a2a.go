package protocols

import (
	"context"
	"encoding/gob"
	"encoding/json"
	"errors"
	"iter"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
)

// Investigate 只接收目标类型。站点、时间窗、工具与预算由启动服务的宿主指定。
type Investigate func(context.Context, inv.Goal) (inv.Report, error)

// Artifact 是对外契约，不传递完整会话、模型轨迹、原始日志和主机清单。
type Artifact struct {
	TaskID     a2a.TaskID        `json:"task_id"`
	Goal       inv.Goal          `json:"goal"`
	Target     string            `json:"target"`
	StartUTC   time.Time         `json:"start_utc"`
	EndUTC     time.Time         `json:"end_utc"`
	Readings   []json.RawMessage `json:"readings"`
	Facts      []inv.Fact        `json:"facts"`
	Conclusion inv.Assessment    `json:"conclusion"`
}

var ErrLocalOnly = errors.New("课堂服务仅允许 http://127.0.0.1:端口")

// SDK 默认内存任务库通过 gob 复制 Data.Value 中的具体类型。线上传输仍是 JSON。
func init() { gob.Register(Artifact{}) }

func localBase(base string) bool {
	addr, err := netip.ParseAddrPort(strings.TrimPrefix(base, "http://"))
	return err == nil && addr.Addr().String() == "127.0.0.1" && addr.Port() != 0 && base == "http://"+addr.String()
}

func NewAgentHandler(base string, run Investigate) (http.Handler, error) {
	if !localBase(base) {
		return nil, ErrLocalOnly
	}
	if run == nil {
		return nil, errors.New("missing investigator")
	}
	card := &a2a.AgentCard{
		Name: "AgentForge Investigator", Version: "1.0.0", Description: "固定站点的离线只读排障。发送 login 或 backup。",
		SupportedInterfaces: []*a2a.AgentInterface{a2a.NewAgentInterface(base+"/invoke", a2a.TransportProtocolJSONRPC)},
		DefaultInputModes:   []string{"text/plain"}, DefaultOutputModes: []string{"application/json"},
		Skills: []a2a.AgentSkill{
			{ID: "login", Name: "登录排障", Description: "调查登录路由、限流、超时与连接池", Tags: []string{"diagnosis"}, Examples: []string{"login"}},
			{ID: "backup", Name: "备份时效", Description: "查询目标应用备份是否超期", Tags: []string{"backup"}, Examples: []string{"backup"}},
		},
	}
	enforce, err := a2asrv.NewAgentCardEnforcer(card)
	if err != nil {
		return nil, err
	}
	handler := a2asrv.NewHandler(a2asrv.AgentExecutorFunc(run.execute), a2asrv.WithCallInterceptors(enforce))
	mux := http.NewServeMux()
	mux.Handle("GET "+a2asrv.WellKnownAgentCardPath, a2asrv.NewStaticAgentCardHandler(card))
	mux.Handle("POST /invoke", a2asrv.NewJSONRPCHandler(handler))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if "http://"+r.Host != base || r.Header.Get("Origin") != "" {
			http.Error(w, "local client required", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
		mux.ServeHTTP(w, r)
	}), nil
}

func (run Investigate) execute(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		m := ec.Message
		if m == nil || m.Role != a2a.MessageRoleUser || ec.StoredTask != nil || len(m.Parts) != 1 || m.Parts[0] == nil || len(m.ReferenceTasks) != 0 {
			yield(nil, a2a.ErrInvalidParams)
			return
		}
		goal := inv.Goal(m.Parts[0].Text())
		if goal != inv.Login && goal != inv.Backup {
			yield(nil, a2a.ErrInvalidParams)
			return
		}
		if !yield(a2a.NewSubmittedTask(ec, m), nil) || !yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateWorking, nil), nil) {
			return
		}

		report, err := run(ctx, goal)
		if ctx.Err() != nil {
			return
		}
		if err != nil || report.StopReason != "stop" || report.Goal != goal {
			yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateFailed, nil), nil)
			return
		}
		// 宿主复算原始读数，舍弃外部提供的描述。缺少可信账本时不交付报告。
		snap, err := inv.Replay(report.Evidence)
		if err != nil || !snap.Matches(report) || snap.Conclusion.Decision != "stop" {
			yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateFailed, nil), nil)
			return
		}
		artifact := Artifact{TaskID: ec.TaskID, Goal: goal, Target: snap.Scope.Target, StartUTC: snap.Scope.StartUTC, EndUTC: snap.Scope.EndUTC,
			Readings: snap.Readings, Facts: snap.Facts, Conclusion: snap.Conclusion}
		part := a2a.NewDataPart(artifact)
		part.MediaType = "application/json"
		if !yield(a2a.NewArtifactEvent(ec, part), nil) {
			return
		}
		yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCompleted, nil), nil)
	}
}
