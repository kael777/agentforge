package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/audit"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

func TestAuditLesson(t *testing.T) {
	dir := t.TempDir()
	call := func(out any, args ...string) {
		t.Helper()
		var buf bytes.Buffer
		if err := runAudit(t.Context(), &buf, dir, args); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(buf.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
	var original, current audit.Entry
	call(&original, "record")
	call(&current, "recheck", original.ID)
	var replay audit.ReplayResult
	call(&replay, "replay", original.ID)
	if original.Report.Final.Decision != ops.DecisionDeny || current.Report.Final.Decision != ops.DecisionRequireApproval ||
		current.RecheckOf != original.ID || !replay.Match || replay.Recomputed.Final.Reason != "below_min_ready" {
		t.Fatalf("原记录 %s，复查 %s，回放是否一致 %t", original.Report.Final.Decision, current.Report.Final.Decision, replay.Match)
	}
	log, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil || bytes.Count(log, []byte("\n")) != 2 || bytes.Contains(log, []byte("127.0.0.1")) {
		t.Fatalf("应仅写两行且不记录临时地址，得到 %v", err)
	}
}

func TestAuditLessonInvalidArguments(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{{"replay"}, {"record", "extra"}, {"replay", "../foo"}, {"recheck", "bad/id"}, {"foo"}} {
		if err := runAudit(t.Context(), &bytes.Buffer{}, dir, args); err == nil {
			t.Errorf("应拒绝 %v", args)
		}
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 0 {
		t.Fatal("非法命令不应创建日志")
	}
}
