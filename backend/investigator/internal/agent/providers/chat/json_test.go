package chat

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
)

func TestJSONModeIsScopedAndUsesVendorLimits(t *testing.T) {
	for _, vendor := range []Vendor{DeepSeek, OpenAI} {
		t.Run(string(vendor), func(t *testing.T) {
			n := 0
			base := local(t, vendor, func(w http.ResponseWriter, r *http.Request) {
				n++
				var data map[string]any
				if json.NewDecoder(r.Body).Decode(&data) != nil {
					t.Error("invalid body")
				}
				mode, _ := data["response_format"].(map[string]any)
				if (n == 1) != (mode["type"] == "json_object") {
					t.Error(mode, n)
				}
				if vendor == OpenAI && (data["max_completion_tokens"] != float64(128) || data["max_tokens"] != nil || data["thinking"] != nil) {
					t.Error(data)
				}
				if vendor == DeepSeek && (data["max_tokens"] != float64(128) || data["max_completion_tokens"] != nil || data["thinking"].(map[string]any)["type"] != "disabled") {
					t.Error(data)
				}
				reply(w, 200, `{"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"{}"}}]}`)
			})
			req := agent.CompletionRequest{Model: "sample", Messages: []agent.Message{{Role: agent.RoleUser, Content: "JSON"}}, MaxOutputTokens: 128}
			for _, p := range []*Provider{base.JSONMode(), base} {
				if _, err := p.Complete(t.Context(), req); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestInvalidReplyRetainsReportedUsage(t *testing.T) {
	p := local(t, DeepSeek, func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, `{"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":""}}],"usage":{"prompt_tokens":12,"completion_tokens":1,"total_tokens":13}}`)
	})
	r, err := p.Complete(t.Context(), question())
	if err == nil || !r.UsageKnown || r.Usage.TotalTokens != 13 {
		t.Fatal(r, err)
	}
}
