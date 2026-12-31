package adkrun

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/memory"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

// MemoryHit 是其他任务中的历史观测。相似度只用于排序和 CLI 预览。
type MemoryHit struct {
	TaskID string                `json:"source_task"`
	Fact   HistoricalObservation `json:"fact"`
	Score  float64               `json:"-"`
}

type indexedFact struct {
	MemoryHit
	vector  []float64
	expires time.Time
}

var ErrNoObservation = errors.New("本问没有可保存的工具观测")

// WithEmbedder 由宿主显式选择向量模型。默认使用离线指标词表。
func WithEmbedder(e memory.Embedder) TaskOption {
	return func(h *taskHost) {
		if e != nil {
			h.embedder = e
		}
	}
}

// 只嵌入 Go 从工具记录中提取的数字。用户问题、模型回答、假设都不能成为索引正文。
func (h taskHost) index(ctx context.Context, key TaskKey, turn SummaryTurn) ([]indexedFact, error) {
	if len(turn.Facts) == 0 || turn.Question == "[已脱敏]" {
		return nil, ErrNoObservation
	}
	var entries []indexedFact
	for _, fact := range turn.Facts {
		v, err := h.embedder.Embed(ctx, fact.Summary)
		if err != nil {
			return nil, err
		}
		if _, ok := memory.Cosine(v, v); !ok {
			return nil, errors.New("观测没有有效向量")
		}
		entries = append(entries, indexedFact{MemoryHit: MemoryHit{TaskID: key.TaskID, Fact: fact}, vector: slices.Clone(v)})
	}
	return entries, ctx.Err()
}

func (h taskHost) rank(ctx context.Context, question string, entries []indexedFact) ([]MemoryHit, error) {
	if len(entries) == 0 || secretMarker.MatchString(question) || !investigation.ValidQuestion(question) {
		return nil, ctx.Err()
	}
	query, err := h.embedder.Embed(ctx, question)
	if err != nil {
		return nil, err
	}
	const minScore, topK = 0.5, 3
	var hits []MemoryHit
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		score, ok := memory.Cosine(query, entry.vector)
		if !ok || score < minScore {
			continue
		}
		hit := entry.MemoryHit
		hit.Score = score
		hits = append(hits, hit)
	}
	// 先看相关性，再看观测时间。固定后续排序，避免 map 遍历顺序影响结果。
	slices.SortFunc(hits, func(a, b MemoryHit) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), b.Fact.EndUTC.Compare(a.Fact.EndUTC),
			cmp.Compare(a.TaskID, b.TaskID), cmp.Compare(b.Fact.Turn, a.Fact.Turn), cmp.Compare(a.Fact.Tool, b.Fact.Tool))
	})
	return hits[:min(len(hits), topK)], nil
}

// 计算查询向量可能等待外部服务。向 CLI 或主模型交付前复核访问权。
func (h taskHost) search(ctx context.Context, key TaskKey, scope ops.Scope, q string, entries []indexedFact) ([]MemoryHit, error) {
	hits, err := h.rank(ctx, q, entries)
	if err != nil {
		return nil, err
	}
	target, err := ops.ParseTarget(scope.Target)
	if err != nil || !h.allow(key.UserID, target) {
		return nil, ErrTaskUnavailable
	}
	return hits, ctx.Err()
}

func (s *Tasks) Remember(ctx context.Context, key TaskKey) (int, error) {
	t, err := s.lookup(ctx, key)
	if err != nil {
		return 0, err
	}
	if !t.active.TryLock() {
		return 0, ErrTaskBusy
	}
	defer t.active.Unlock()
	if _, err = s.refresh(ctx, key, t.target, t.scope); err != nil {
		return 0, err
	}
	state, err := s.state(ctx, key, t)
	if err != nil {
		return 0, err
	}
	pending := t.memory.pending
	expiry := t.completedAt.Add(retentionSeconds * time.Second)
	if len(pending) == 0 || pending[len(pending)-1].Turn != state.Turns || !time.Now().Before(expiry) {
		return 0, ErrNoObservation
	}
	entries, err := s.index(ctx, key, pending[len(pending)-1])
	if err != nil {
		return 0, err
	}
	if !s.allow(key.UserID, t.target) {
		return 0, ErrTaskUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t.shared = slices.DeleteFunc(t.shared, func(e indexedFact) bool { return e.Fact.Turn == state.Turns || !time.Now().Before(e.expires) })
	for _, entry := range entries {
		entry.expires = expiry
		t.shared = append(t.shared, entry)
	}
	return len(entries), nil
}

func (s *Tasks) Forget(ctx context.Context, key TaskKey) error {
	t, err := s.lookup(ctx, key)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t.shared = nil
	return nil
}

func (s *Tasks) Recall(ctx context.Context, key TaskKey, q string) ([]MemoryHit, error) {
	t, err := s.lookup(ctx, key)
	if err != nil {
		return nil, err
	}
	scope, err := s.refresh(ctx, key, t.target, t.scope)
	if err != nil {
		return nil, err
	}
	return s.retrieve(ctx, key, scope, q)
}

func (s *Tasks) retrieve(ctx context.Context, key TaskKey, scope ops.Scope, q string) ([]MemoryHit, error) {
	var entries []indexedFact
	now := time.Now()
	s.mu.Lock()
	for source, t := range s.tasks {
		if source.UserID != key.UserID || source == key || !sameBinding(t.scope, scope) {
			continue
		}
		for _, e := range t.shared {
			if now.Before(e.expires) {
				entries = append(entries, e)
			}
		}
	}
	s.mu.Unlock()
	return s.search(ctx, key, scope, q, entries)
}
