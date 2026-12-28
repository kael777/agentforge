package audit

import (
	"context"
	"errors"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/inventory"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/policy"
)

// CurrentChecks 全部由宿主从当前授权范围组装，不能从历史数据构造检查器。
type CurrentChecks struct {
	Service inventory.Service
	Tasks   []ops.ReadinessTask
	Limit   int
	Plan    Plan
}

// Recheck 只沿用历史记录的目标身份。新观测生成独立的审计记录。
func Recheck(ctx context.Context, store Store, scope Scope, id string, current CurrentChecks) (Entry, error) {
	old, err := load(store, scope, id)
	if err != nil {
		return Entry{}, err
	}
	rules, err := current.Plan.compile()
	if err != nil {
		return Entry{}, err
	}
	service := current.Service
	if err := service.Validate(); err != nil {
		return Entry{}, err
	}
	if service.ID != old.Snapshot.Service.ID || service.Readiness == nil {
		return Entry{}, errors.New("service changed or readiness unavailable")
	}
	members := make(map[string]bool, len(service.Instances))
	for _, instance := range service.Instances {
		members[instance.ID] = true
	}
	target := old.Snapshot.TargetID
	if !members[target] || len(current.Tasks) != len(members) {
		return Entry{}, errors.New("current service does not cover target or checks")
	}
	for _, task := range current.Tasks {
		if !members[task.InstanceID] {
			return Entry{}, errors.New("check outside current service")
		}
	}
	// 批量检查器在派发前还会拒绝重复实例和非法并发上限。
	maxAge := time.Duration(service.Readiness.MaxAgeSeconds) * time.Second
	rows, err := ops.CheckReadinessBatch(ctx, current.Tasks, current.Limit, maxAge)
	if err != nil {
		return Entry{}, err
	}
	in := policy.DrainInput{Service: service, TargetID: target, Rows: rows, Now: time.Now().UTC()}
	return record(store, scope, in, current.Plan, rules, id)
}
