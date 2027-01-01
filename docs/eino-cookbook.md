# Eino Cookbook · 用 Go 写一个查库存助手

问模型「商品 A100 还有几件？」库存明明写在 Go 程序里，模型怎么才能查到？

Eino 是一个 Go 框架，能把模型和你的函数接起来。下面用同一个问题跑三种方式。只需要会写 Go 函数和结构体，可以从空目录开始。

| 运行方式 | 谁决定查库存 | 需要 API Key |
|---|---|---|
| `go run .` | 你直接传入商品编号 | 否 |
| `go run . chat` | 普通聊天，模型看不到库存表 | 是 |
| `go run . agent` | 模型可以请求调用工具，Go 执行查询 | 是 |

## 准备一个小项目

安装 [Go](https://go.dev/dl/) 后在终端执行。示例用 Go 1.27.5 验证。

```sh
mkdir eino-demo
cd eino-demo
go mod init example.com/eino-demo
go get github.com/cloudwego/eino@v0.9.24 github.com/cloudwego/eino-ext/components/model/deepseek@v0.1.7 github.com/bytedance/sonic@v1.16.0
```

在这个目录新建下面两个文件。首次安装需要下载依赖，默认运行不访问模型。

### stock.go · 把一个 Go 函数变成工具

```go
package main

import (
	"context"
	"fmt"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/components/tool/utils"
)

type StockQuery struct {
	SKU string `json:"sku" jsonschema:"description=商品编号，例如 A100"`
}

func lookup(ctx context.Context, q StockQuery) (string, error) {
	fmt.Println("→ 执行 get_stock")
	if q.SKU == "" {
		return "", fmt.Errorf("缺少商品编号")
	}
	stock := map[string]int{"A100": 7, "B200": 0}
	n, ok := stock[q.SKU]
	if !ok {
		return "查无此商品", nil
	}
	return fmt.Sprintf("库存 %d 件", n), nil
}

func stockTool() (tool.InvokableTool, error) {
	return utils.InferTool("get_stock", "按商品编号查询当前库存", lookup)
}
```

`SKU` 就是商品编号。`json:"sku"` 告诉 Go 怎样读取 `{"sku":"A100"}`。`jsonschema` 里的描述帮助模型理解该填什么。[InferTool](https://pkg.go.dev/github.com/cloudwego/eino@v0.9.24/components/tool/utils#InferTool) 读取函数签名，生成工具说明并包装函数。缺少必填值时，仍由 `lookup` 自己拒绝。

### main.go · 选择调用方式

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/cloudwego/eino-ext/components/model/deepseek"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/flow/agent/react"
	"github.com/cloudwego/eino/schema"
)

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	t, err := stockTool()
	check(err)

	// 不带参数时，只在本机执行工具。
	if len(os.Args) == 1 {
		result, err := t.InvokableRun(ctx, `{"sku":"A100"}`)
		check(err)
		fmt.Println(result)
		return
	}
	if len(os.Args) != 2 || (os.Args[1] != "chat" && os.Args[1] != "agent") {
		log.Fatal("可选参数为 chat 或 agent")
	}
	key := os.Getenv("DEEPSEEK_API_KEY")
	if key == "" {
		log.Fatal("请先配置 DEEPSEEK_API_KEY")
	}
	model, err := deepseek.NewChatModel(ctx, &deepseek.ChatModelConfig{
		APIKey: key, Model: "deepseek-flash", MaxTokens: 256,
		ThinkingConfig: &deepseek.ThinkingConfig{Type: "disabled"},
	})
	check(err)
	messages := []*schema.Message{
		schema.SystemMessage("用中文回答。有库存工具就调用它。没有数据就说不知道，别猜。"),
		schema.UserMessage("商品 A100 还有几件？"),
	}
	// 普通聊天只发送消息。
	if os.Args[1] == "chat" {
		reply, err := model.Generate(ctx, messages)
		check(err)
		fmt.Println(reply.Content)
		return
	}

	// Agent 把工具说明一并发给模型，并处理工具调用。
	a, err := react.NewAgent(ctx, &react.AgentConfig{
		ToolCallingModel: model,
		ToolsConfig:      compose.ToolsNodeConfig{Tools: []tool.BaseTool{t}},
		MaxStep:          6,
	})
	check(err)
	reply, err := a.Generate(ctx, messages)
	check(err)
	fmt.Println(reply.Content)
}
```

## 配方一 · 先在本机验工具

保存两个文件后运行。

```sh
go mod tidy
go run .
```

预期输出如下。

```text
→ 执行 get_stock
库存 7 件
```

`InvokableRun` 接收 JSON，把它转成 `StockQuery` 再执行 `lookup`。试着只改 `main.go` 里这行 JSON 的商品编号。`B200` 返回「库存 0 件」，`C300` 返回「查无此商品」。这就是 Go 里 `n, ok := stock[q.SKU]` 要取两个返回值的原因。

## 配方二 · 普通聊天

后两种方式会调用 [DeepSeek API](https://api-docs.deepseek.com/)，可能产生费用。先在本机通过环境变量 `DEEPSEEK_API_KEY` 提供密钥，别把密钥写进代码。只想体验本地工具可以到此为止。

```sh
go run . chat
```

`SystemMessage` 说明回答规则，`UserMessage` 放用户的问题。`model.Generate` 只收到这两条消息。即使它猜中了 7，也没有查过库存。观察终端，此时不会打印「执行 get_stock」。

## 配方三 · 让 Agent 自己查

```sh
go run . agent
```

[react.NewAgent](https://pkg.go.dev/github.com/cloudwego/eino@v0.9.24/flow/agent/react#NewAgent) 将模型和工具放在一起。一次成功查询通常这样完成。

1. 模型收到问题和工具说明，提出调用 `get_stock`，参数为 `{"sku":"A100"}`。
2. Eino 在本机调用 `lookup`。终端打印「执行 get_stock」，模型收到「库存 7 件」。
3. 模型根据结果回答「A100 还剩 7 件」。

实际措辞和工具选择可能变化。看不到执行提示时，先检查工具描述和用户问题。`MaxStep` 限制执行步数，30 秒超时限制整个过程的等待时间。一次 `a.Generate` 可能包含多次模型请求。

**换成自己的业务**　例如查快递，把 `StockQuery` 改成运单号参数，把 `lookup` 换成查询物流的只读函数，再更新工具名、说明和问题。先用本机模式检查输入和输出，再把工具交给模型。云端会收到工具结果，只返回回答问题所需的字段。
