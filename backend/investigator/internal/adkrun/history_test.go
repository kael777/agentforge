package adkrun

import (
	"fmt"
	"testing"

	"google.golang.org/genai"

	"github.com/kael777/agentforge/backend/investigator/internal/agent"
)

func TestHistoryKeepsCompletedAnswersNotStaleTools(t *testing.T) {
	var contents []*genai.Content
	for i := 1; i <= 5; i++ {
		contents = append(contents,
			genai.NewContentFromText(fmt.Sprintf("问题%d", i), genai.RoleUser),
			&genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{ID: "c1", Name: "http_overview"}}}},
			&genai.Content{Role: genai.RoleUser, Parts: []*genai.Part{{FunctionResponse: &genai.FunctionResponse{ID: "c1", Name: "http_overview", Response: map[string]any{"content": "旧证据"}}}}},
			genai.NewContentFromText(fmt.Sprintf("回答%d", i), genai.RoleModel))
	}
	contents = append(contents, genai.NewContentFromText("未完成", genai.RoleUser), genai.NewContentFromText("再查一次", genai.RoleUser))
	got, err := messages(contents, "")
	if err != nil || len(got) != 9 || got[0].Content != "问题2" || got[7].Content != "回答5" || got[8].Content != "再查一次" {
		t.Fatal(got, err)
	}
	for i, m := range got {
		if m.ToolResult != nil || len(m.ToolCalls) > 0 || (i%2 == 0) != (m.Role == agent.RoleUser) {
			t.Fatal(got)
		}
	}
}
