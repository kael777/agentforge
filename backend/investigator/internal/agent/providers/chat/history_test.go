package chat

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
)

func TestFollowUpHistoryOnWire(t *testing.T) {
	for _, vendor := range []Vendor{OpenAI, DeepSeek} {
		t.Run(string(vendor), func(t *testing.T) {
			p := local(t, vendor, func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Messages []struct{ Role, Content string }
				}
				if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Messages) != 3 ||
					body.Messages[1].Role != "assistant" || body.Messages[1].Content != "观测到 5 次" || body.Messages[2].Content != "现在呢？" {
					t.Error("缺少上一轮回答或当前追问")
				}
				reply(w, 200, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"重新检查"}}]}`)
			})
			req := question()
			req.Messages = []agent.Message{{Role: agent.RoleUser, Content: "错误数？"}, {Role: agent.RoleAssistant, Content: "观测到 5 次"}, {Role: agent.RoleUser, Content: "现在呢？"}}
			if _, err := p.Complete(t.Context(), req); err != nil {
				t.Fatal(err)
			}
			req.Messages[1].Content = ""
			if _, err := requestParams(req); !errors.Is(err, ErrInvalidRequest) {
				t.Fatal("不能回填空回答")
			}
		})
	}
}
