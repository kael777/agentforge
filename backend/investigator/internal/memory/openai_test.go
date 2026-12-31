package memory

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
)

func TestOpenAIEmbeddingOnWire(t *testing.T) {
	for _, tc := range []struct {
		response string
		valid    bool
	}{
		{`{"model":"lesson","data":[{"index":0,"embedding":[0.25,-0.75]}]}`, true},
		{`{"model":"wrong","data":[{"index":0,"embedding":[1]}]}`, false},
		{`{"model":"lesson","data":[]}`, false},
		{`{"model":"lesson","data":[{"index":0,"embedding":[0,0]}]}`, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			if r.Method != "POST" || r.URL.Path != "/v1/embeddings" || json.NewDecoder(r.Body).Decode(&body) != nil ||
				body["input"] != "服务端报错" || body["model"] != "lesson" || body["encoding_format"] != "float" || len(body) != 3 {
				t.Error(body)
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, tc.response)
		}))
		service := openai.NewEmbeddingService(option.WithBaseURL(srv.URL+"/v1"), option.WithAPIKey("local"), option.WithUnsafeAllowHTTP())
		e := OpenAI{Service: service, Model: "lesson"}
		got, err := e.Embed(t.Context(), "服务端报错")
		srv.Close()
		if (err == nil) != tc.valid || tc.valid && !slices.Equal(got, []float64{0.25, -0.75}) {
			t.Fatal(got, err)
		}
	}
}
