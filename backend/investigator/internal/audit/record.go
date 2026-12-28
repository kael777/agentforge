// Package audit 记录单服务摘流评估，历史回放只读取当时的快照。
package audit

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/inventory"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/policy"
)

var ErrAppend = errors.New("append audit entry")

// Store 由调用方选定。没有修改历史记录的接口。
type Store interface {
	Append(Entry) error
	Get(scope Scope, id string) (Entry, error)
}

// Scope 来自可信宿主。查询时不能从待查询的日志中提取身份。
type Scope struct {
	Actor       string `json:"actor"`
	Environment string `json:"environment"`
	App         string `json:"app"`
}

func (s Scope) valid() bool {
	return ops.ValidResourceName(s.Actor) && ops.ValidResourceName(s.Environment) && ops.ValidResourceName(s.App)
}

// Rule 保存宿主配置的规则树。跳过的规则也属于当时的计划。
type Rule struct {
	Name     string `json:"name"`
	Children []Rule `json:"children,omitempty"`
}

type Plan struct {
	Mode  policy.EvaluationMode `json:"mode"`
	Rules []Rule                `json:"rules"`
}

type Observation struct {
	InstanceID string             `json:"instance_id"`
	State      ops.ReadinessState `json:"state"`
	ObservedAt *time.Time         `json:"observed_at,omitempty"`
	Failed     bool               `json:"failed"`
}

type Snapshot struct {
	Service      inventory.Service `json:"service"`
	TargetID     string            `json:"target_id"`
	EvaluatedAt  time.Time         `json:"evaluated_at"`
	Observations []Observation     `json:"observations"`
	Plan         Plan              `json:"plan"`
}

const (
	schemaVersion = 1
	policyVersion = "drain-v1"
)

type Entry struct {
	SchemaVersion int                     `json:"schema_version"`
	PolicyVersion string                  `json:"policy_version"`
	ID            string                  `json:"id"`
	RecordedAt    time.Time               `json:"recorded_at"`
	RecheckOf     string                  `json:"recheck_of,omitempty"`
	Scope         Scope                   `json:"scope"`
	Snapshot      Snapshot                `json:"snapshot"`
	Report        policy.EvaluationReport `json:"report"`
}

// Record 只评估一次。存储失败时不能将内存里的放行结果返回给调用方。
func Record(store Store, scope Scope, in policy.DrainInput, plan Plan) (Entry, error) {
	rules, err := plan.compile()
	if err != nil {
		return Entry{}, err
	}
	return record(store, scope, in, plan, rules, "")
}

func record(store Store, scope Scope, in policy.DrainInput, plan Plan, rules policy.AllOf, recheckOf string) (Entry, error) {
	if !scope.valid() || in.Now.IsZero() || !ops.ValidResourceName(in.TargetID) {
		return Entry{}, errors.New("invalid audit scope, target or time")
	}
	if err := in.Service.Validate(); err != nil {
		return Entry{}, err
	}
	snapshot := Snapshot{Service: in.Service, TargetID: in.TargetID, EvaluatedAt: in.Now, Plan: plan}
	for _, row := range in.Rows {
		if !ops.ValidResourceName(row.InstanceID) || !row.Result.State.Valid() {
			return Entry{}, errors.New("invalid audit observation")
		}
		snapshot.Observations = append(snapshot.Observations, Observation{
			InstanceID: row.InstanceID, State: row.Result.State, ObservedAt: row.Result.ObservedAt,
			Failed: row.Err != nil,
		})
	}
	// 结构体赋值仍会共享切片和指针。按日志格式冻结一份独立的快照，
	// 保证内存中的 Entry 和写入存储的历史数据都不受调用方后续修改影响。
	data, err := json.Marshal(snapshot)
	if err != nil {
		return Entry{}, err
	}
	var frozen Snapshot
	if err := json.Unmarshal(data, &frozen); err != nil {
		return Entry{}, err
	}
	report, evalErr := rules.EvaluateReport(in, plan.Mode)
	entry := Entry{
		SchemaVersion: schemaVersion, PolicyVersion: policyVersion,
		ID: "run-" + strings.ToLower(rand.Text()), RecordedAt: time.Now().UTC(), RecheckOf: recheckOf,
		Scope: scope, Snapshot: frozen, Report: report,
	}
	if err := store.Append(entry); err != nil {
		return Entry{}, errors.Join(evalErr, fmt.Errorf("%w: %w", ErrAppend, err))
	}
	return entry, evalErr
}
