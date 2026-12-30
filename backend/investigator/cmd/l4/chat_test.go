package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestPersistentChat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "l4.sqlite")
	runChat := func(user, input string) string {
		t.Helper()
		var out bytes.Buffer
		err := runCLI(t.Context(), []string{"--chat", user, "--db", path}, strings.NewReader(input), &out)
		if err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if got := runChat("kael", "/new api demo/shop\n查采样覆盖\n/quit"); !strings.Contains(got, "第 1 问 · scrape_status") {
		t.Fatal(got)
	}
	if got := runChat("alice", "/use api\n现在呢？"); strings.Contains(got, "demo/shop") || !strings.Contains(got, "请先选择任务") {
		t.Fatal(got)
	}
	if got := runChat("kael", "/use api\n/state\n现在呢？"); !strings.Contains(got, "已提问 1 次") || !strings.Contains(got, "第 2 问 · scrape_status") {
		t.Fatal(got)
	}
	for _, args := range [][]string{{"--chat", "kael", "--db"}, {"--chat", "kael", "--db", ""}, {"--chat", "kael", "--url", path}} {
		if err := runCLI(t.Context(), args, strings.NewReader(""), &bytes.Buffer{}); err == nil {
			t.Fatal(args)
		}
	}
}

func TestSessionDemo(t *testing.T) {
	var out bytes.Buffer
	if err := run(t.Context(), []string{"--sessions"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"kael/api · demo/shop · 第 1 问 · scrape_status",
		"kael/blog · demo/blog · 第 1 问 · http_overview",
		"alice/api · demo/blog · 第 1 问 · http_overview",
		"kael/api · demo/shop · 第 2 问 · scrape_status",
		"现在呢", "采样覆盖", "37 次请求",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("缺少 %q\n%s", want, out.String())
		}
	}
}

func TestChatSwitchAndFollowUp(t *testing.T) {
	input := `/new shop demo/shop
查采样覆盖
/new blog demo/blog
查 5xx
/use shop
现在呢？
/state
查 5xx
再查一次
/quit
查 5xx`
	var out bytes.Buffer
	if err := chat(t.Context(), "kael", "", strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"第 2 问 · scrape_status", "第 4 问 · http_overview", "已提问 2 次", "采样覆盖", "实例 3/3", "网关 2/2"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("缺少 %q\n%s", want, out.String())
		}
	}
	if strings.Count(out.String(), "200 次请求") != 2 || strings.Count(out.String(), "37 次请求") != 1 {
		t.Fatal(out.String())
	}
}

func TestChatDeniedSwitchClearsSelection(t *testing.T) {
	var out bytes.Buffer
	input := `/new ok demo/blog
/new nope demo/shop
查 5xx
/use ok
/use missing
查 5xx
/new bad prod/blog
查 5xx
/use ok
/state`
	if err := chat(t.Context(), "alice", "", strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "次请求") || !strings.Contains(out.String(), "已提问 0 次") ||
		strings.Count(out.String(), "请先选择任务") != 3 {
		t.Fatal(out.String())
	}
	if err := chat(t.Context(), "admin", "", strings.NewReader(""), &out); err == nil {
		t.Fatal("未知身份")
	}
}
