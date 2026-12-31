// Package approval 演示单进程的一次性审批。它只有模拟器，没有任何主机执行入口。
package approval

import (
	"context"
	"encoding/json/v2"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/source"
)

const (
	reviewWindow = 5 * time.Minute
	grantWindow  = 2 * time.Minute
)

// Propose 是唯一可以交给模型工具适配器的能力。不能从这个函数拿回 Lab。
type Propose func(context.Context, []byte) (Plan, error)
type ReadSite func(context.Context, ops.Target) (source.Site, error)

// Plan 按值传递。宿主保留原件，批准与消费均只接收 ID。
type Plan struct {
	ID        string    `json:"id"`
	Action    string    `json:"action"`
	Target    string    `json:"target"`
	Service   string    `json:"service"`
	Instance  string    `json:"instance"`
	Revision  int       `json:"revision"`
	Gateways  int       `json:"gateways"`
	Remaining int       `json:"remaining"`
	MinReady  int       `json:"min_ready"`
	CreatedAt time.Time `json:"created_at"`
	Deadline  time.Time `json:"deadline"`
}

type Event struct {
	Plan
	At               time.Time `json:"at"`
	Actor            string    `json:"actor"`
	State            string    `json:"state"`
	Reason           string    `json:"reason"`
	ExpiresAt        time.Time `json:"expires_at,omitzero"`
	CheckedAt        time.Time `json:"checked_at,omitzero"`
	CheckedRemaining int       `json:"checked_remaining"` // 仅在 CheckedAt 非零时有意义。
}

// Lab 由课堂宿主持有，一次会话只处理一个申请，角色名为固定的教学身份。
type Lab struct {
	mu        sync.Mutex
	now       func() time.Time
	read      ReadSite
	authorize Authorize
	checked   snapshot
	plan      Plan
	baseline  snapshot
	state     string
	expires   time.Time
	events    []Event
}

func NewLab(now func() time.Time, read ReadSite, authorize Authorize) *Lab {
	if now == nil {
		now = time.Now
	}
	return &Lab{now: now, read: read, authorize: authorize, state: "new"}
}

type refusal string

func (r refusal) Error() string { return string(r) }

// 仅记录受控字段。底层错误和模型原文不会进入审计。
func (l *Lab) record(at time.Time, actor, state, reason string) {
	l.state = state
	l.events = append(l.events, Event{Plan: l.plan, At: at, Actor: actor, State: state, Reason: reason, ExpiresAt: l.expires,
		CheckedAt: l.checked.observed, CheckedRemaining: l.checked.remaining})
}

func (l *Lab) block(at time.Time, actor, reason string) error {
	state := "blocked"
	if reason == "approval_expired" || reason == "request_expired" {
		state = "expired"
	}
	l.record(at, actor, state, reason)
	return refusal(reason)
}

func (l *Lab) History() []Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.events)
}

func (l *Lab) Proposer() Propose {
	return func(ctx context.Context, raw []byte) (Plan, error) {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.state != "new" {
			return Plan{}, refusal("request_closed")
		}
		// 只允许宿主预先划定的单实例动作。v2 严格匹配键名，拒绝重复键。
		var input struct {
			Action   string `json:"action"`
			Instance string `json:"instance"`
		}
		start := l.now()
		if len(raw) > 2048 || json.Unmarshal(raw, &input, json.RejectUnknownMembers(true)) != nil || input.Action != "restart" || input.Instance != "api-02" {
			return Plan{}, l.block(start, "agent", "proposal_denied")
		}
		l.plan = Plan{ID: uuid.NewString(), Action: input.Action, Instance: input.Instance, Target: "demo/shop", Service: "api", CreatedAt: start, Deadline: start.Add(reviewWindow)}
		if !l.allowed("agent", "request") {
			return Plan{}, l.block(start, "agent", "permission_denied")
		}
		snap, reason := l.inspect(ctx, l.plan)
		at := l.now()
		if err := l.validTime(at, start, false); err != nil {
			return Plan{}, err
		}
		if reason != "" {
			return Plan{}, l.block(at, "agent", reason)
		}
		l.plan.Revision, l.plan.Gateways = snap.revision, snap.gateways
		l.plan.Remaining, l.plan.MinReady = snap.remaining, snap.minReady
		l.baseline = snap
		l.record(at, "agent", "pending", "manual_approval_required")
		return l.plan, nil
	}
}

// validTime 在锁内调用。所有时间窗都是左闭右开，到达截止时刻即拒绝。
func (l *Lab) validTime(at, from time.Time, granted bool) error {
	if at.IsZero() || from.IsZero() || at.Before(from) {
		return l.block(at, "policy", "clock_regressed")
	}
	if granted && !at.Before(l.expires) {
		return l.block(at, "policy", "approval_expired")
	}
	if !at.Before(l.plan.Deadline) {
		return l.block(at, "policy", "request_expired")
	}
	return nil
}

// Approve 只能由宿主的审批通道调用，不能通过重复批准来续期。
func (l *Lab) Approve(id string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if id != l.plan.ID || l.state != "pending" {
		return refusal("not_pending")
	}
	if !l.allowed("agent", "request") || !l.allowed("on-call", "approve") {
		return l.block(l.now(), "on-call", "permission_denied")
	}
	at := l.now()
	if err := l.validTime(at, l.events[len(l.events)-1].At, false); err != nil {
		return err
	}
	l.expires = at.Add(grantWindow)
	if l.plan.Deadline.Before(l.expires) {
		l.expires = l.plan.Deadline
	}
	l.record(at, "on-call", "approved", "human_approved")
	return nil
}

func (l *Lab) Reject(id string) error {
	return l.closeReview(id, true)
}

// Dismiss 代表没有收到有效的确认，不在审计中冒充人工拒绝。
func (l *Lab) Dismiss(id string) error {
	return l.closeReview(id, false)
}

func (l *Lab) closeReview(id string, explicit bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if id != l.plan.ID || l.state != "pending" {
		return refusal("not_pending")
	}
	at := l.now()
	if err := l.validTime(at, l.events[len(l.events)-1].At, false); err != nil {
		return err
	}
	if !explicit {
		return l.block(at, "policy", "confirmation_missing")
	}
	l.record(at, "on-call", "rejected", "human_rejected")
	return nil
}

func (l *Lab) Revoke(id string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if id != l.plan.ID || l.state != "approved" && l.state != "checking" {
		return refusal("not_approved")
	}
	l.record(l.now(), "on-call", "revoked", "human_revoked")
	return nil
}

// Simulate 先占用申请，再释放锁做复检，让人工撤销可以及时生效。
// 最后在同一临界区校验有效期并消费一次。唯一效果是写入本进程的模拟事件。
func (l *Lab) Simulate(ctx context.Context, id string) error {
	l.mu.Lock()
	if id != l.plan.ID || l.state != "approved" {
		l.mu.Unlock()
		return refusal("not_approved")
	}
	if !l.permitted() {
		err := l.block(l.now(), "simulator", "permission_denied")
		l.mu.Unlock()
		return err
	}
	start := l.now()
	if err := l.validTime(start, l.events[len(l.events)-1].At, true); err != nil {
		l.mu.Unlock()
		return err
	}
	p := l.plan
	l.record(start, "simulator", "checking", "preflight")
	l.mu.Unlock()

	snap, reason := l.inspect(ctx, p)

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.state != "checking" {
		return refusal("not_approved")
	}
	if !l.permitted() {
		return l.block(l.now(), "simulator", "permission_denied")
	}
	if reason == "" || reason == "below_min_ready" {
		l.checked = snap
	}
	at := l.now()
	if err := l.validTime(at, start, true); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return l.block(at, "simulator", "cancelled")
	}
	if reason != "" {
		return l.block(at, "simulator", reason)
	}
	if snap.observed.Before(start) || !snap.observed.After(l.baseline.observed) || !snap.fresh(at) {
		return l.block(at, "simulator", "stale_observation")
	}
	if snap.inventory != l.baseline.inventory {
		return l.block(at, "simulator", "inventory_changed")
	}
	if snap.states != l.baseline.states {
		return l.block(at, "simulator", "readiness_changed")
	}
	l.record(at, "simulator", "simulated", "dry_run_only")
	return nil
}
