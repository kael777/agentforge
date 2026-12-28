package audit

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

type countingChecker struct{ calls atomic.Int32 }

func (c *countingChecker) Check(context.Context) (ops.ReadinessResult, error) {
	c.calls.Add(1)
	now := time.Now()
	return ops.ReadinessResult{State: ops.ReadinessReady, ObservedAt: &now}, nil
}

func TestRecheckIsNewEvidence(t *testing.T) {
	store := NewJSONL(t.TempDir())
	in, plan := fixture()
	in.Rows[1].Result.State = ops.ReadinessNotReady
	original, err := Record(store, demoScope, in, plan)
	if err != nil || original.Report.Final.Decision != ops.DecisionDeny {
		t.Fatalf("期望历史拒绝，得到 %+v, %v", original, err)
	}

	checker := &countingChecker{}
	current := CurrentChecks{Service: in.Service, Plan: plan, Limit: 1, Tasks: []ops.ReadinessTask{
		{InstanceID: "worker-01", Checker: checker}, {InstanceID: "worker-02", Checker: checker},
	}}
	current.Plan.Rules = current.Plan.Rules[:1]
	current.Service.Instances[0].Host = "new-node"
	newEntry, err := Recheck(t.Context(), store, demoScope, original.ID, current)
	if err != nil || checker.calls.Load() != 2 || newEntry.ID == original.ID || newEntry.RecheckOf != original.ID ||
		!newEntry.Report.Final.Allowed() || newEntry.Snapshot.Service.Instances[0].Host != "new-node" {
		t.Fatalf("应按当前清单和规则重新检查，得到 %+v, %v", newEntry, err)
	}
	replayed, err := Replay(store, demoScope, original.ID)
	if err != nil || !replayed.Match || replayed.Recomputed.Final.Decision != ops.DecisionDeny || checker.calls.Load() != 2 {
		t.Fatalf("历史回放不应发起探测，得到 %+v, %v", replayed, err)
	}
}

func TestRecheckRejectsBeforeCallingTools(t *testing.T) {
	store := NewJSONL(t.TempDir())
	in, plan := fixture()
	e, err := Record(store, demoScope, in, plan)
	if err != nil {
		t.Fatal(err)
	}
	checker := &countingChecker{}
	for _, tc := range []struct {
		name   string
		change func(*Scope, *CurrentChecks)
	}{
		{"other_actor", func(s *Scope, c *CurrentChecks) { s.Actor = "other" }},
		{"other_service", func(s *Scope, c *CurrentChecks) { c.Service.ID = "other" }},
		{"removed_target", func(s *Scope, c *CurrentChecks) { c.Service.Instances = c.Service.Instances[1:] }},
		{"foreign_task", func(s *Scope, c *CurrentChecks) { c.Tasks[1].InstanceID = "other" }},
		{"invalid_plan", func(s *Scope, c *CurrentChecks) { c.Plan.Rules = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scope := demoScope
			current := CurrentChecks{Service: in.Service, Plan: plan, Limit: 1, Tasks: []ops.ReadinessTask{
				{InstanceID: "worker-01", Checker: checker}, {InstanceID: "worker-02", Checker: checker},
			}}
			tc.change(&scope, &current)
			if _, err := Recheck(t.Context(), store, scope, e.ID, current); err == nil || checker.calls.Load() != 0 {
				t.Fatalf("拒绝前不应调用检查器，得到 %d 次，错误 %v", checker.calls.Load(), err)
			}
		})
	}
}
