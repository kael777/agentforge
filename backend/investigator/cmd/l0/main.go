// Command l0 prints a single offline model turn. No tools are installed.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/fake"
	"github.com/kael777/agentforge/backend/investigator/lessons/l0"
)

func main() {
	// 假模型按顺序返回预设回复。它不会根据问题自行选择工具。
	model := fake.New(fake.Reply(agent.CompletionResponse{
		Message: agent.Message{
			Role: agent.RoleAssistant,
			ToolCalls: []agent.ToolCall{{
				ID: "c1", Name: "scrape_status", Arguments: json.RawMessage(`{}`),
			}},
		},
		FinishReason: agent.FinishReasonToolCalls,
	}))

	reply, err := l0.Reference(context.Background(), model, "最近五分钟登录接口恢复了吗？")
	if err != nil {
		log.Fatal(err)
	}

	// 读取实际发送的请求快照，让请求和回复可以逐项对照。
	requests := model.Requests()
	out := json.NewEncoder(os.Stdout)
	out.SetIndent("", "  ")
	fmt.Println("L0 · 离线单轮演示")
	for i, req := range requests {
		fmt.Printf("\n[请求 %d] 发给假模型的内容\n", i+1)
		if err := out.Encode(req); err != nil {
			log.Fatal(err)
		}
	}
	fmt.Println("\n[回复] 假模型要求调用工具")
	if err := out.Encode(reply); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("\n模型请求 %d 次，提出 %d 个工具调用。程序在执行工具前停止。\n", len(requests), len(reply.Message.ToolCalls))
}
