package audit

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRecentIsScopedReadOnlyAndNewestFirst(t *testing.T) {
	dir := t.TempDir()
	store := NewJSONL(dir)
	empty, err := store.Recent(demoScope)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty: %+v, %v", empty, err)
	}
	if files, _ := os.ReadDir(dir); len(files) > 0 {
		t.Fatal("read created files")
	}
	in, plan := fixture()
	first, err := Record(store, demoScope, in, plan)
	if err != nil {
		t.Fatal(err)
	}
	other := demoScope
	other.App = "blog"
	if _, err := Record(store, other, in, plan); err != nil {
		t.Fatal(err)
	}
	in.TargetID = "worker-02"
	last, err := Record(store, demoScope, in, plan)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := NewJSONL(dir).Recent(demoScope)
	if err != nil || len(rows) != 2 || rows[0].ID != last.ID || rows[1].ID != first.ID || rows[0].TargetID != "worker-02" || rows[0].Final.Decision != "require_approval" {
		t.Fatalf("got %+v, %v", rows, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte("cut"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Recent(demoScope); err == nil {
		t.Fatal("truncated log")
	}
}
