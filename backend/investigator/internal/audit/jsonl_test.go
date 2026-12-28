package audit

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
	"github.com/kael777/agentforge/backend/investigator/internal/policy"
)

func TestJSONLRoundTrip(t *testing.T) {
	dir := t.TempDir()
	store := NewJSONL(dir)
	in, plan := fixture()
	plan.Mode = policy.ModeFast
	in.Service.MinReady = 2
	first, err := Record(store, demoScope, in, plan)
	if err != nil {
		t.Fatal(err)
	}
	in.Service.MinReady = 1
	_, err = Record(store, demoScope, in, plan)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "events.jsonl")
	before, err := os.ReadFile(path)
	if err != nil || bytes.Count(before, []byte("\n")) != 2 {
		t.Fatalf("应有两行, %v", err)
	}
	if err := store.Append(first); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("重复 ID 未拒绝，得到 %v", err)
	}
	reopened := NewJSONL(dir)
	got, err := Replay(reopened, demoScope, first.ID)
	if err != nil || !got.Match || got.Recomputed.Final.Decision != ops.DecisionDeny ||
		got.Recomputed.Results[1].Status != policy.RuleSkipped {
		t.Fatalf("重开后应按原来的下限和模式回放，得到 %+v, %v", got, err)
	}
	for _, other := range []Scope{{"someone", "demo", "shop"}, {"operator", "prod", "shop"}, {"operator", "demo", "blog"}} {
		if _, err := Replay(reopened, other, first.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("跨范围读取未拒绝，得到 %v", err)
		}
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("只读回放或重复写入改变了历史记录")
	}
}

func TestJSONLInvalidLookup(t *testing.T) {
	dir := t.TempDir()
	store := NewJSONL(dir)
	for _, id := range []string{"", "../events", `..\events`, "file.jsonl"} {
		if _, err := store.Get(demoScope, id); err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("未拒绝非法 ID %q", id)
		}
	}
	if _, err := store.Get(demoScope, "missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("未知记录应返回未找到，得到 %v", err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatal("查询不应创建文件")
	}
}

func TestJSONLConcurrentAppend(t *testing.T) {
	store := NewJSONL(t.TempDir())
	in, plan := fixture()
	e, err := Record(store, demoScope, in, plan)
	if err != nil {
		t.Fatal(err)
	}
	e.ID = "run-concurrent"
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- store.Append(e) }()
	}
	first, second := <-results, <-results
	if !(first == nil && errors.Is(second, ErrDuplicate) || second == nil && errors.Is(first, ErrDuplicate)) {
		t.Fatalf("并发写入同一 ID 应只有一次成功，得到 %v, %v", first, second)
	}
}

func TestJSONLRejectsDamagedLog(t *testing.T) {
	for _, tail := range []string{"broken\n", `{"id":"unfinished"`} {
		dir := t.TempDir()
		path := filepath.Join(dir, "events.jsonl")
		if err := os.WriteFile(path, []byte(tail), 0600); err != nil {
			t.Fatal(err)
		}
		in, plan := fixture()
		store := NewJSONL(dir)
		if _, err := store.Get(demoScope, "run-x"); err == nil || errors.Is(err, ErrNotFound) {
			t.Fatalf("损坏的记录被忽略，得到 %v", err)
		}
		entry, err := Record(store, demoScope, in, plan)
		if err == nil || entry.Report.Final.Valid() {
			t.Fatal("不能在坏行后追加或返回有效结论")
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != tail {
			t.Fatal("原始文件被修改")
		}
	}
}
