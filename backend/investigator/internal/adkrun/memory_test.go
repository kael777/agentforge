package adkrun

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
	"github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/memory"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

type memoryTasks interface {
	lessonTasks
	Remember(context.Context, TaskKey) (int, error)
	Recall(context.Context, TaskKey, string) ([]MemoryHit, error)
	Forget(context.Context, TaskKey) error
}

func TestMemoryIsolationAndRAG(t *testing.T) {
	for _, mode := range []string{"memory", "sqlite"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			reader, _ := fixture(t)
			model := fake.New(ask(call("c1", "http_overview")), done("未验证的根因 50 次错误"), done("回顾历史"))
			file := filepath.Join(t.TempDir(), "memory.db")
			var s memoryTasks = NewTasks(model, "offline", reader, permit)
			if mode == "sqlite" {
				s = openTasks(t, file, model, reader)
			}
			src := TaskKey{"kael", "incident"}
			dst := TaskKey{"kael", "next"}
			other := TaskKey{"alice", "next"}
			another := TaskKey{"kael", "other"}
			short := TaskKey{"kael", "short"}
			for _, key := range []TaskKey{src, dst, other, another, short} {
				target, window := blog, 15*time.Minute
				if key == another {
					target = shop
				}
				if key == short {
					window = 5 * time.Minute
				}
				if err := s.Create(ctx, key, target, window); err != nil {
					t.Fatal(err)
				}
			}
			const q = "服务端报错"
			if _, err := s.Ask(ctx, src, "私有问题 5xx"); err != nil {
				t.Fatal(err)
			}
			if hits, err := s.Recall(ctx, dst, q); err != nil || len(hits) != 0 {
				t.Fatal("未授权分享", hits, err)
			}
			for range 2 {
				if n, err := s.Remember(ctx, src); err != nil || n != 1 {
					t.Fatal(n, err)
				}
			}
			if mode == "sqlite" {
				if err := s.(*SQLiteTasks).Close(); err != nil {
					t.Fatal(err)
				}
				s = openTasks(t, file, model, reader)
			}
			for _, key := range []TaskKey{src, other, another, short} {
				// 同时检查向量命中和仅能来自 BM25 的数字命中。
				for _, query := range []string{q, "37"} {
					if hits, err := s.Recall(ctx, key, query); err != nil || len(hits) > 0 {
						t.Fatal("泄露或重复", key, hits, err)
					}
				}
			}
			if hits, err := s.Recall(ctx, dst, "37"); err != nil || len(hits) != 1 || hits[0].Score != 0 || hits[0].BM25 <= 0 {
				t.Fatal("关键词独立召回失败", hits, err)
			}
			for _, query := range []string{"采样覆盖", "天气", "密码 abc 5xx"} {
				if hits, err := s.Recall(ctx, dst, query); err != nil || len(hits) > 0 {
					t.Fatal(query, hits, err)
				}
			}
			hits, err := s.Recall(ctx, dst, q)
			if err != nil || len(hits) != 1 || hits[0].TaskID != "incident" || hits[0].Fact.Turn != 1 || hits[0].Fact.EvidenceID != "E001" || !strings.Contains(hits[0].Fact.Summary, "37 次请求") {
				t.Fatal(hits, err)
			}
			result, err := s.Ask(ctx, dst, q)
			if err != nil || len(result.Evidence) > 0 || result.Usage.ToolCalls != 0 || reader.reads != 1 {
				t.Fatal(result, err)
			}
			last := model.Requests()[2]
			task, h := modelInput(t, last)
			if len(h) != 1 || h[0].Content != q || len(task.Memories) != 1 || task.Memories[0].TaskID != "incident" || len(task.Observations) != 0 ||
				strings.Contains(last.Messages[0].Content, "incident") || strings.Contains(last.Messages[1].Content, "私有问题") || strings.Contains(last.Messages[1].Content, "未验证的根因") {
				t.Fatal(last.Messages)
			}
			if _, err := s.Remember(ctx, dst); !errors.Is(err, ErrNoObservation) {
				t.Fatal("不能转存检索到的内容", err)
			}
			if err := s.Forget(ctx, src); err != nil {
				t.Fatal(err)
			}
			if hits, err := s.Recall(ctx, dst, q); err != nil || len(hits) > 0 {
				t.Fatal("撤回失败", hits, err)
			}
		})
	}
}

// 在一次真实的向量计算后模拟撤权或并发推进问次。
type afterEmbedding struct {
	memory.Metrics
	after func()
}

func (e *afterEmbedding) Embed(ctx context.Context, q string) ([]float64, error) {
	v, err := e.Metrics.Embed(ctx, q)
	if e.after != nil {
		e.after()
	}
	return v, err
}

func TestMemoryRechecksAccessAfterEmbedding(t *testing.T) {
	for _, mode := range []string{"memory", "sqlite"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			reader, _ := fixture(t)
			model := fake.New(ask(call("c1", "http_overview")), done("一"), done("不应发送"))
			embed := &afterEmbedding{}
			allowed := true
			allow := func(string, ops.Target) bool { return allowed }
			var tasks memoryTasks = NewTasks(model, "offline", reader, allow, WithEmbedder(embed))
			if mode == "sqlite" {
				db, err := OpenSQLiteTasks(ctx, filepath.Join(t.TempDir(), "rag.sqlite"), model, "offline", reader, allow, WithEmbedder(embed))
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				tasks = db
			}
			a, b := TaskKey{"kael", "a"}, TaskKey{"kael", "b"}
			for _, k := range []TaskKey{a, b} {
				if err := tasks.Create(ctx, k, shop, 15*time.Minute); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := tasks.Ask(ctx, a, "查 5xx"); err != nil {
				t.Fatal(err)
			}
			if _, err := tasks.Remember(ctx, a); err != nil {
				t.Fatal(err)
			}
			embed.after = func() { allowed = false }
			if hits, err := tasks.Recall(ctx, b, "5xx"); !errors.Is(err, ErrTaskUnavailable) || len(hits) > 0 {
				t.Fatal("撤权后仍可读取", hits, err)
			}
			allowed = true
			if _, err := tasks.Ask(ctx, b, "历史 5xx"); !errors.Is(err, ErrTaskUnavailable) || model.Remaining() != 1 {
				t.Fatal("撤权后仍发送到主模型", err)
			}
		})
	}
}

func TestMemorySQLiteSourceExpiryAndVersion(t *testing.T) {
	ctx := t.Context()
	reader, _ := fixture(t)
	model := fake.New(ask(call("c1", "http_overview")), done("一"))
	s := openTasks(t, filepath.Join(t.TempDir(), "expiry.db"), model, reader)
	a, b := TaskKey{"kael", "a"}, TaskKey{"kael", "b"}
	for _, k := range []TaskKey{a, b} {
		if err := s.Create(ctx, k, shop, 15*time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Ask(ctx, a, "查 5xx"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Remember(ctx, a); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		sql  string
		want int
	}{
		{"UPDATE af_memories SET space='incompatible'", 0},
		{"UPDATE af_memories SET space='metrics-v1'", 1},
		{"UPDATE af_memories SET evidence_id='E999'", 0},
		{"UPDATE af_memories SET evidence_id='E001'", 1},
		{`UPDATE af_tasks SET binding=json_set(binding,'$.revision',9) WHERE task_id='a'`, 0},
		{`UPDATE af_tasks SET binding=json_set(binding,'$.revision',7) WHERE task_id='a'`, 1},
		{"UPDATE af_turns SET created_at=0", 0},
	} {
		if _, err := s.db.ExecContext(ctx, tc.sql); err != nil {
			t.Fatal(err)
		}
		if hits, err := s.Recall(ctx, b, "5xx"); err != nil || len(hits) != tc.want {
			t.Fatal(tc.sql, hits, err)
		}
	}
	if err := s.prune(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM af_memories").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestMemoryRanking(t *testing.T) {
	var items []indexedFact
	for _, entry := range []struct {
		id string
		v  []float64
	}{
		{"weak", []float64{1, 3, 0, 0, 0}},
		{"z", []float64{1, 1, 0, 0, 0}},
		{"b", []float64{1, 1, 0, 0, 0}},
		{"a", []float64{1, 1, 0, 0, 0}},
		{"best", []float64{1, 0, 0, 0, 0}},
	} {
		items = append(items, indexedFact{MemoryHit: MemoryHit{TaskID: entry.id}, vector: entry.v})
	}
	h := taskHost{embedder: memory.Metrics{}}
	hits, err := h.rank(t.Context(), "5xx", items)
	if err != nil || len(hits) != 3 || hits[0].TaskID != "best" || hits[1].TaskID != "a" || hits[2].TaskID != "b" {
		t.Fatal(hits, err)
	}
	if got, err := h.rank(t.Context(), "5xx", items[:1]); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
}

func TestMemoryBudgetDropsLowestScoreFirst(t *testing.T) {
	_, req := fixture(t)
	h := []agent.Message{{Role: agent.RoleUser, Content: "5xx"}}
	b := ContextBuilder{Scope: req.Scope, Task: TaskContext{Memories: []MemoryHit{{TaskID: "best"}, {TaskID: "second"}}}}
	b.Task.Memories = b.Task.Memories[:1]
	m, err := b.Build(h)
	if err != nil {
		t.Fatal(err)
	}
	used, _, err := (TokenBudget{}).measure(m, nil, investigation.ModelOutputTokens)
	if err != nil {
		t.Fatal(err)
	}
	b.Task.Memories = b.Task.Memories[:2]
	p := summaryPlan{settings: SummaryOptions{Budget: TokenBudget{Window: used + investigation.ModelOutputTokens}}}
	msgs, err := p.build(t.Context(), b, h, nil)
	if err != nil {
		t.Fatal(err)
	}
	task, history := modelInput(t, agent.CompletionRequest{Messages: msgs})
	if len(task.Memories) != 1 || task.Memories[0].TaskID != "best" || len(history) != 1 || len(b.Task.Memories) != 2 {
		t.Fatal(task, history)
	}
}
