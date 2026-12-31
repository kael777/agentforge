package main

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIndexMaintenanceCLI(t *testing.T) {
	if os.Getenv("AF_L47_TEST") != "1" {
		t.Skip("requires local pgvector")
	}
	t.Chdir("../..")
	file := filepath.Join(t.TempDir(), "maintenance.sqlite")
	run := func(python, script string, wants ...string) {
		t.Helper()
		var out bytes.Buffer
		args := []string{"--chat", "kael", "--db", file, "--pg"}
		if python != "" {
			args = append(args, "--minilm", python)
		}
		if err := runCLI(t.Context(), args, strings.NewReader(script), &out); err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(out.String(), want) {
				t.Fatalf("missing %q in %s", want, out.String())
			}
		}
	}
	run("", "/new incident demo/shop\n查 5xx\n/remember\n/sync\n/check\n/repair\n/dead\n/retry bad\n", "已检查 1", "重新排队 0", "暂无死信", "用法 /retry")
	// 只修改这个测试新建的临时 SQLite 文件。模拟 PG 缺失和本地损坏记录。
	inject := func(query string) {
		t.Helper()
		db, err := sql.Open("sqlite", file)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	inject("UPDATE af_vector_state SET version=version+1,pending=0")
	run("", "/check\n/repair\n/sync\n/check\n", "落后 1", "重新排队 1", "落后 0")
	inject("UPDATE af_memories SET vector='broken'")
	run("", "/sync\n/sync\n/sync\n/dead\n/index\n", "死信 1", "失败 3 次", "invalid_vector")
	run("", "/use incident\n/remember\n/sync\n/check\n", "本次确认 1", "死信 0")
	if py := os.Getenv("AF_L48_PYTHON"); py != "" {
		run(py, "/activate\n/stage\n/activate\n/sync\n/check\n/new review demo/shop\n/recall 5xx\n", "尚未", "本批准备 1", "已切换 1", "向量来源 pgvector", "来源 incident")
		run("", "/use review\n/recall 5xx\n/stage\n/activate\n/sync\n/recall 5xx\n", "当前模型与已启用", "本批准备 1", "已切换 1", "向量来源 pgvector")
	}
	run("", "/use incident\n/forget\n/sync\n/check\n", "本次确认 1", "已检查 1")
}
