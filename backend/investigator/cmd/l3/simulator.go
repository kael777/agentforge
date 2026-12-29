package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/kael777/agentforge/backend/investigator/internal/evidence"
	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

// 这里只能读 SDK 实际发来的对话。模拟模型没有读取器，也看不到命令行参数。
type message struct {
	Role, Content string
	CallID        string `json:"tool_call_id"`
	Calls         []struct {
		ID       string
		Function struct{ Name, Arguments string }
	} `json:"tool_calls"`
}

func simulator(out io.Writer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var input struct{ Messages []message }
		if json.NewDecoder(r.Body).Decode(&input) != nil || len(input.Messages) == 0 || input.Messages[0].Role != "user" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		history := input.Messages
		w.Header().Set("Content-Type", "application/json")
		requestTool := func(id, name string) {
			fmt.Fprintf(out, "[模型第 %d 轮] 收到 %d 条消息，申请 %s({})，id=%s\n", len(history)/2+1, len(history), name, id)
			fmt.Fprintf(w, `{"choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":null,"tool_calls":[{"id":%q,"type":"function","function":{"name":%q,"arguments":"{}"}}]}}]}`, id, name)
		}
		if len(history) == 1 {
			requestTool("c1", "http_overview")
			return
		}
		var overview ops.Overview
		if (len(history) != 3 && len(history) != 5) || !readPair(history[1:3], "c1", "http_overview", "E001", &overview) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		api := overview.API
		summary := fmt.Sprintf("API 共 %d 次请求，%d 次 5xx。[E001]", api.Requests, api.Errors5xx)
		if len(history) == 3 {
			fmt.Fprintln(out, "[观测] c1 → E001", summary)
			if api.Errors5xx > 0 {
				requestTool("c2", "scrape_status")
				return
			}
		} else {
			var coverage ops.Coverage
			if !readPair(history[3:5], "c2", "scrape_status", "E002", &coverage) {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			samples := fmt.Sprintf("有样本的实例 %d/%d，网关 %d/%d。[E002]", coverage.Instances.Observed, coverage.Instances.Expected, coverage.Gateways.Observed, coverage.Gateways.Expected)
			fmt.Fprintln(out, "[观测] c2 → E002", samples)
			summary += " " + samples
		}
		fmt.Fprintf(out, "[模型第 %d 轮] 收到 %d 条消息，返回 stop\n", len(history)/2+1, len(history))
		fmt.Fprintf(w, `{"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":%q}}]}`, summary)
	}
}

func readPair(pair []message, id, name, ref string, dest any) bool {
	a, b := pair[0], pair[1]
	if a.Role != "assistant" || len(a.Calls) != 1 || a.Calls[0].ID != id || a.Calls[0].Function.Name != name ||
		a.Calls[0].Function.Arguments != "{}" || b.Role != "tool" || b.CallID != id {
		return false
	}
	var obs evidence.Observation
	return json.Unmarshal([]byte(b.Content), &obs) == nil && obs.ID == ref && json.Unmarshal(obs.Data, dest) == nil
}
