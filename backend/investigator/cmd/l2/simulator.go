package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/kael777/agentforge/backend/investigator/internal/ops"
)

// simulator 不持有指标读取器。第二次回答只能从收到的 tool.content 中取数。
func simulator(name string, out io.Writer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role, Content string
				ToolCallID    string `json:"tool_call_id"`
				Calls         []struct {
					ID       string
					Function struct{ Name, Arguments string }
				} `json:"tool_calls"`
			} `json:"messages"`
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || json.Unmarshal(body, &req) != nil {
			w.WriteHeader(400)
			return
		}
		var pretty bytes.Buffer
		_ = json.Indent(&pretty, body, "", "  ")
		fmt.Fprintf(out, "\n%s %s\n%s\n", r.Method, r.URL.Path, pretty.String())
		w.Header().Set("Content-Type", "application/json")
		if len(req.Messages) == 1 && req.Messages[0].Role == "user" {
			fmt.Fprintf(out, "[模型申请] %s({})  id=c1\n", name)
			fmt.Fprintf(w, `{"choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":%q,"arguments":"{}"}}]}}]}`, name)
			return
		}
		if len(req.Messages) != 3 {
			w.WriteHeader(400)
			return
		}
		a, b := req.Messages[1], req.Messages[2]
		if a.Role != "assistant" || len(a.Calls) != 1 || a.Calls[0].ID != "c1" || a.Calls[0].Function.Name != name ||
			a.Calls[0].Function.Arguments != "{}" || b.Role != "tool" || b.ToolCallID != "c1" {
			w.WriteHeader(400)
			return
		}
		text, ok := answerFromEvidence(name, b.Content)
		if !ok {
			w.WriteHeader(400)
			return
		}
		fmt.Fprintf(w, `{"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":%q}}]}`, text)
	}
}

func answerFromEvidence(name, content string) (string, bool) {
	var e struct {
		ID   string          `json:"evidence_id"`
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal([]byte(content), &e) != nil || e.ID != "E001" {
		return "", false
	}
	if name == "scrape_status" {
		var c ops.Coverage
		if json.Unmarshal(e.Data, &c) != nil || c.Instances.Expected == 0 {
			return "", false
		}
		return fmt.Sprintf("实例采样 %d/%d，网关采样 %d/%d。[%s]", c.Instances.Observed, c.Instances.Expected, c.Gateways.Observed, c.Gateways.Expected, e.ID), true
	}
	var h ops.Overview
	if json.Unmarshal(e.Data, &h) != nil || h.Scope.Target == "" {
		return "", false
	}
	return fmt.Sprintf("%s 最近 15 分钟 API 共 %d 次请求，%d 次 5xx。[%s]", h.Scope.Target, h.API.Requests, h.API.Errors5xx, e.ID), true
}
