package audit

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/inventory"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/policy"
)

var demoScope = Scope{Actor: "operator", Environment: "demo", App: "shop"}

func fixture() (policy.DrainInput, Plan) {
	at := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	svc := inventory.Service{
		ID: "worker", Type: inventory.ServiceTypeWorker, Protocol: inventory.ProtocolNone, MinReady: 1,
		Readiness: &inventory.ReadinessProbe{Heartbeat: &inventory.HeartbeatProbe{}, MaxAgeSeconds: 30},
		Instances: []inventory.Instance{{ID: "worker-01", Host: "node-a"}, {ID: "worker-02", Host: "node-b"}},
	}
	sample := ops.ReadinessResult{State: ops.ReadinessReady, ObservedAt: &at}
	in := policy.DrainInput{Service: svc, TargetID: "worker-01", Now: at.Add(30 * time.Second),
		Rows: []ops.InstanceReadiness{{InstanceID: "worker-01", Result: sample}, {InstanceID: "worker-02", Result: sample}}}
	return in, Plan{Mode: policy.ModeFull, Rules: []Rule{{Name: "drain_capacity"}, {Name: "require_approval"}}}
}

// 只保存 JSON 字节，模拟关闭程序后重新读取。回放没有检查器或模型依赖。
type memoryStore struct {
	data []byte
}

func (s *memoryStore) Append(e Entry) error {
	data, err := json.Marshal(e)
	s.data = data
	return err
}

func (s *memoryStore) Get(scope Scope, id string) (Entry, error) {
	var e Entry
	err := json.Unmarshal(s.data, &e)
	return e, err
}

func TestReplaySnapshot(t *testing.T) {
	store := &memoryStore{}
	in, plan := fixture()
	entry, err := Record(store, demoScope, in, plan)
	if err != nil || entry.Report.Final.Decision != ops.DecisionRequireApproval {
		t.Fatalf("历史观测恰好 30 秒，期望待审批，得到 %+v, %v", entry, err)
	}
	// 之后的配置和观测变化不能影响当时的判断。
	in.Service.MinReady = 2
	in.Service.Instances[0].Host = "moved"
	in.Rows[1].Result.State = ops.ReadinessNotReady
	plan.Rules[0].Name = "unknown"
	if entry.Snapshot.Service.Instances[0].Host != "node-a" || entry.Snapshot.Plan.Rules[0].Name != "drain_capacity" {
		t.Error("返回的快照仍指向调用者的清单或规则")
	}
	before := bytes.Clone(store.data)
	got, err := Replay(store, demoScope, entry.ID)
	if err != nil || !got.Match || got.Recomputed.Final.Decision != ops.DecisionRequireApproval ||
		!got.Recomputed.EvaluatedAt.Equal(in.Now) || !bytes.Equal(before, store.data) {
		t.Fatalf("未能复现历史结论，得到 %+v, %v", got, err)
	}
}

func TestReplayRejectsWrongIdentityVersionOrPlan(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Entry)
	}{
		{"id", func(e *Entry) { e.ID = "wrong" }},
		{"scope", func(e *Entry) { e.Scope.Actor = "other" }},
		{"schema", func(e *Entry) { e.SchemaVersion++ }},
		{"policy_version", func(e *Entry) { e.PolicyVersion = "future" }},
		{"unknown_rule", func(e *Entry) { e.Snapshot.Plan.Rules[0].Name = "restart" }},
		{"empty_group", func(e *Entry) { e.Snapshot.Plan.Rules = []Rule{{Name: "all_of"}} }},
		{"children_on_leaf", func(e *Entry) { e.Snapshot.Plan.Rules[0].Children = []Rule{{Name: "drain_capacity"}} }},
		{"unknown_mode", func(e *Entry) { e.Snapshot.Plan.Mode = "other" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in, plan := fixture()
			store := &memoryStore{}
			e, err := Record(store, demoScope, in, plan)
			if err != nil {
				t.Fatal(err)
			}
			id := e.ID
			tc.change(&e)
			if err := store.Append(e); err != nil {
				t.Fatal(err)
			}
			if result, err := Replay(store, demoScope, id); err == nil || result.Recomputed.Final.Valid() {
				t.Fatalf("不应按错误身份、版本或规则评估，得到 %+v, %v", result, err)
			}
		})
	}
}

func TestReplayPreservesFailedProbeWithoutRawText(t *testing.T) {
	store := &memoryStore{}
	in, plan := fixture()
	// 即使状态字段看起来正常，带错误的样本也不能计入容量。
	in.Rows[1].Err = errors.New("secret error details")
	in.Rows[1].Result.Reason = "private raw content"
	entry, err := Record(store, demoScope, in, plan)
	if err != nil || entry.Report.Final.Reason != "incomplete_observations" {
		t.Fatalf("期望缺测，得到 %+v, %v", entry.Report, err)
	}
	if bytes.Contains(store.data, []byte("secret")) || bytes.Contains(store.data, []byte("private")) {
		t.Fatal("保存了底层错误或原始样本文本")
	}
	got, err := Replay(store, demoScope, entry.ID)
	if err != nil || !got.Match || got.Recomputed.Final.Reason != "incomplete_observations" {
		t.Fatalf("失败样本在回放中被错误计入容量，得到 %+v, %v", got, err)
	}
}

func TestReplayComparesDetailsExceptTiming(t *testing.T) {
	store := &memoryStore{}
	in, plan := fixture()
	plan.Rules = []Rule{{Name: "all_of", Children: plan.Rules}}
	e, err := Record(store, demoScope, in, plan)
	if err != nil {
		t.Fatal(err)
	}
	duration := time.Hour
	e.Report.Results[0].Children[0].Duration = &duration
	if err := store.Append(e); err != nil {
		t.Fatal(err)
	}
	got, err := Replay(store, demoScope, e.ID)
	if err != nil || !got.Match || *got.Original.Results[0].Children[0].Duration != duration {
		t.Fatalf("耗时不同不能影响比较或丢掉原始耗时，得到 match=%t, %v", got.Match, err)
	}
	e.Report.Results[0].Children[0].Result.Reason = "changed"
	if err := store.Append(e); err != nil {
		t.Fatal(err)
	}
	got, err = Replay(store, demoScope, e.ID)
	if err != nil || got.Match {
		t.Fatalf("只改子规则也应发现差异，得到 match=%t, %v", got.Match, err)
	}
}
