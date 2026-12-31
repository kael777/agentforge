package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
	"github.com/kael777/agentforge/backend/investigator/internal/agent/providers/chat"
	inv "github.com/kael777/agentforge/backend/investigator/internal/investigation"
	"github.com/kael777/agentforge/backend/investigator/internal/report"
)

// loopback 与 live 走相同的 OpenAI Go SDK。模拟端只看到 HTTP 请求，不导入评测答案。
func connect(v chat.Vendor, live bool) (agent.LLMProvider, func(), error) {
	var p *chat.Provider
	var err error
	close := func() {}
	if live {
		p, err = chat.New(v)
	} else {
		srv := httptest.NewServer(simulator(v))
		close = srv.Close
		p, err = chat.NewLocal(v, srv.URL)
	}
	if err != nil {
		close()
		return nil, nil, err
	}
	return p.JSONMode(), close, nil
}

func simulator(v chat.Vendor) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var wire struct {
			Model    string          `json:"model"`
			Messages []agent.Message `json:"messages"`
			Tools    json.RawMessage `json:"tools"`
			Format   struct {
				Type string `json:"type"`
			} `json:"response_format"`
			Thinking struct {
				Type string `json:"type"`
			} `json:"thinking"`
			Limit           int `json:"max_tokens"`
			CompletionLimit int `json:"max_completion_tokens"`
		}
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer local-placeholder" ||
			json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&wire) != nil ||
			wire.Model != model(v) || len(wire.Tools) > 0 || wire.Format.Type != "json_object" || len(wire.Messages) != 2 ||
			wire.Messages[0].Role != agent.RoleSystem || wire.Messages[1].Role != agent.RoleUser {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if v == chat.DeepSeek && (r.URL.Path != "/chat/completions" || wire.Limit != inv.ModelOutputTokens || wire.CompletionLimit != 0 || wire.Thinking.Type != "disabled") ||
			v == chat.OpenAI && (r.URL.Path != "/v1/chat/completions" || wire.CompletionLimit != inv.ModelOutputTokens || wire.Limit != 0 || wire.Thinking.Type != "") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var responder agent.LLMProvider = inv.OfflinePlanner{}
		input, output := 100, 20
		if strings.HasPrefix(wire.Messages[1].Content, "[") {
			responder = report.OfflineWriter{}
			input, output = 200, 40
		}
		answer, err := responder.Complete(r.Context(), agent.CompletionRequest{Messages: wire.Messages})
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   wire.Model,
			"choices": []any{map[string]any{"index": 0, "message": answer.Message, "finish_reason": "stop"}},
			"usage":   map[string]int{"prompt_tokens": input, "completion_tokens": output, "total_tokens": input + output},
		})
	})
}
