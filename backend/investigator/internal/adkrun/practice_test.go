package adkrun

import (
	"errors"
	"flag"
	"testing"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool"

	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
)

var practice = flag.Bool("practice", false, "验证你组装的 ADK Agent 和 Runner")

// 第一组填空。只替换两个 nil，从形参里选出对应的值。
func yourAgent(llm model.LLM, registered []tool.Tool) llmagent.Config {
	return llmagent.Config{
		Name:  "investigator",
		Model: nil, // ① 谁根据历史消息决定下一步？
		Tools: nil, // ② 哪些工具可以交给 ADK 调度？
	}
}

// 第二组填空。仍然只替换两个 nil，不需要创建新的模型、工具或会话。
func yourRunner(root agent.Agent, sessions session.Service) runner.Config {
	return runner.Config{
		AppName:           "agentforge",
		Agent:             nil, // ③ 从哪个已构建好的 Agent 开始？
		SessionService:    nil, // ④ 谁保存本次对话里的事件？
		AutoCreateSession: true,
	}
}

func TestADKPractice(t *testing.T) {
	if !*practice {
		t.Skip("加 -practice 验收 L4 填空")
	}
	reader, req := fixture(t)
	llm := fake.New(ask(call("c1", "http_overview")), done("完成 [E001]"))
	r := Runner{Model: llm, ModelName: "offline", Reader: reader}
	got, err := r.run(t.Context(), req, func(m model.LLM, available []tool.Tool) (*runner.Runner, error) {
		cfg := yourAgent(m, available)
		if cfg.Model == nil {
			return nil, errors.New("第 ① 空，Model 需要一个 model.LLM")
		}
		if len(cfg.Tools) != len(available) {
			return nil, errors.New("第 ② 空，Tools 需要已注册的工具列表")
		}
		root, err := llmagent.New(cfg)
		if err != nil {
			return nil, err
		}
		exec := yourRunner(root, session.InMemoryService())
		if exec.Agent == nil {
			return nil, errors.New("第 ③ 空，Agent 需要 llmagent.New 返回的对象")
		}
		if exec.SessionService == nil {
			return nil, errors.New("第 ④ 空，SessionService 需要会话服务")
		}
		return runner.New(exec)
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Proposal != "完成 [E001]" || len(got.Evidence) != 1 || reader.reads != 1 || got.Usage.ModelCalls != 2 {
		t.Fatal("期望两次模型调用、一次读取、一份证据", got)
	}
	t.Log("ADK 已完成工具申请、工具回填和最终回答")
}
