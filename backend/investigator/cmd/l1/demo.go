package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
)

// 只有本机实验展示请求体。服务端按声明返回固定样本，不运行模型，也不访问运维数据。
func demoServer(out io.Writer) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		var req struct {
			Tools []json.RawMessage `json:"tools"`
		}
		if err != nil || json.Unmarshal(body, &req) != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var pretty bytes.Buffer
		_ = json.Indent(&pretty, body, "", "  ")
		fmt.Fprintf(out, "[1] 本机模拟 · SDK 发出的请求体\n%s %s\n%s\n", r.Method, r.URL.Path, pretty.String())
		w.Header().Set("Content-Type", "application/json")
		if len(req.Tools) == 0 {
			_, _ = io.WriteString(w, `{"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"缺少最近五分钟的 HTTP 错误统计，暂时无法判断。"}}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"http_overview","arguments":"{}"}}]}}]}`)
	}))
}
