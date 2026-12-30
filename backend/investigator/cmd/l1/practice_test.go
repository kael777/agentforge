package main

import (
	"encoding/json"
	"flag"
	"testing"

	"github.com/openai/openai-go/v4"
)

var practice = flag.Bool("practice", false, "验收你写的 SDK 请求参数")

// 只改这个函数。练习直接操作 SDK 的类型，不使用密钥，不会发出请求。
func yourParams(question string) openai.ChatCompletionNewParams {
	var p openai.ChatCompletionNewParams
	// 1. 把 p.Model 设为 "deepseek-flash"。
	p.Model = "deepseek-flash"
	// 2. 给 p.Messages 追加 openai.UserMessage(question)。
	p.Messages = append(p.Messages, openai.UserMessage(question))
	// 3. 用 openai.Int(64) 给 p.MaxTokens 赋值。
	p.MaxTokens = openai.Int(64)
	return p
}

func TestSDKPractice(t *testing.T) {
	if !*practice {
		t.Skip("用 -practice 单独验收 L1 练习")
	}
	for _, q := range []string{"最近有 5xx 吗？", "哪个实例未就绪？"} {
		body, err := json.Marshal(yourParams(q))
		if err != nil {
			t.Fatal(err)
		}
		var wire struct {
			Model    string
			Messages []struct{ Role, Content string }
			Limit    int `json:"max_tokens"`
		}
		if err := json.Unmarshal(body, &wire); err != nil {
			t.Fatal(err)
		}
		t.Logf("SDK 序列化结果 %s", body)
		if wire.Model != "deepseek-flash" {
			t.Error("第一步，设置 Model")
		}
		if len(wire.Messages) != 1 || wire.Messages[0].Role != "user" || wire.Messages[0].Content != q {
			t.Error("第二步，用传入的问题生成一条 user 消息")
		}
		if wire.Limit != 64 {
			t.Error("第三步，设置 DeepSeek 的 max_tokens 为 64")
		}
	}
}
