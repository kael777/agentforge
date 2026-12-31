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

func TestChatRemembersGoalAndEvidence(t *testing.T) {
	for _, path := range []string{"", filepath.Join(t.TempDir(), "lesson.sqlite")} {
		var out bytes.Buffer
		input := `/new api demo/shop
调查昨晚发布是否导致商城 5xx 升高
检查采样覆盖
网关呢？
有哪些实例？
再查一次采样
我们最开始想验证什么？
上次查到什么？
现在呢？
/quit`
		if err := chat(t.Context(), "kael", path, strings.NewReader(input), &out); err != nil {
			t.Fatal(err)
		}
		for _, part := range []string{
			"第 6 问 · 未调用工具", "第 1 问的目标是调查昨晚发布是否导致商城 5xx 升高",
			"第 7 问 · 未调用工具", "第 5 问 · scrape_status · E001", "2026-12-26T10:15:00Z",
			"第 8 问 · scrape_status",
		} {
			if !strings.Contains(out.String(), part) {
				t.Fatalf("缺少 %q\n%s", part, out.String())
			}
		}
	}
}

// 固定资料、真实 ADK 调用与离线模型。检验最终回答引用和数字，避免只评检索排名。
func TestRAGGrounding(t *testing.T) {
	for _, tc := range []struct{ name, question, source, value string }{
		{"paraphrase", "历史上有服务端报错吗？", "第 1 问 · http_overview", "200 次请求，5 次 5xx"},
		{"tool", "历史上 scrape_status 查到了什么？", "第 2 问 · scrape_status", "实例 3/3，网关 2/2"},
		{"keyword", "历史上有 200 次记录吗？", "第 1 问 · http_overview", "200 次请求，5 次 5xx"},
		{"count", "历史上有 5 次 5xx 吗？", "第 1 问 · http_overview", "200 次请求，5 次 5xx"},
		{"wrong_count", "历史上有 0 次 5xx 吗？", "", ""},
		{"wrong_code", "历史上网关有 ECONNRESET 吗？", "", ""},
		{"unknown", "历史上有磁盘告警吗？", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			input := "/new monday demo/shop\n查 5xx\n/remember\n查采样\n/remember\n/new friday demo/shop\n" + tc.question + "\n/quit"
			if err := chat(t.Context(), "kael", "", strings.NewReader(input), &out); err != nil {
				t.Fatal(err)
			}
			_, answer, ok := strings.Cut(out.String(), "kael/friday · demo/shop · 第 1 问 · 未调用工具")
			if !ok {
				t.Fatal(out.String())
			}
			if tc.source == "" {
				if !strings.Contains(answer, "未找到相关历史观测") || strings.Contains(answer, "来源") {
					t.Fatal(answer)
				}
				return
			}
			want := "来源 monday · " + tc.source + " · E001 · 截至 2026-12-26T10:15:00Z · "
			if strings.Count(answer, "来源 ") != 1 || !strings.Contains(answer, want) || !strings.Contains(answer, tc.value) {
				t.Fatal(answer)
			}
		})
	}
}

func TestChatLongTermMemory(t *testing.T) {
	for _, path := range []string{"", filepath.Join(t.TempDir(), "rag.sqlite")} {
		var out bytes.Buffer
		input := `/new incident demo/shop
查 5xx
/remember
/remember
假设：连接池耗尽
/remember
/new followup demo/shop
/recall 服务端报错
/state
历史上有服务端报错吗？
现在呢？
/use incident
/forget
/use followup
/recall 服务端报错
/quit`
		if err := chat(t.Context(), "kael", path, strings.NewReader(input), &out); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"本问没有可保存的工具观测", "相似度 0.707", "第 1 问 · 未调用工具", "第 2 问 · http_overview", "未找到相关历史观测"} {
			if !strings.Contains(out.String(), want) {
				t.Fatalf("缺少 %s\n%s", want, out.String())
			}
		}
		if strings.Count(out.String(), "来源 incident · 第 1 问 · http_overview · E001") != 2 ||
			strings.Count(out.String(), "followup · demo/shop · api · 15m0s · 已提问 0 次") != 2 {
			t.Fatal(out.String())
		}
	}
}

func TestChatSummary(t *testing.T) {
	for _, path := range []string{"", filepath.Join(t.TempDir(), "summary.db")} {
		input := `/new shop demo/shop
查 5xx
假设：发布后连接池紧张
检查采样
现在呢？
再查一次
/summary
查采样
/summary
现在呢？
/summary
/state
/quit`
		var out bytes.Buffer
		if err := chat(t.Context(), "kael", path, strings.NewReader(input), &out); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"第 2 问 · 未调用工具", "暂无已提交的摘要", "摘要覆盖至第 1 问", "摘要覆盖至第 2 问", "事实 · 第 1 问 · http_overview · E001", "假设（未核实） · 第 2 问 · 发布后连接池紧张", "已提问 7 次"} {
			if !strings.Contains(out.String(), want) {
				t.Fatalf("缺少 %s\n%s", want, out.String())
			}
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
