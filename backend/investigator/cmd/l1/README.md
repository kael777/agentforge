# L1 · 用 OpenAI Go SDK 向 DeepSeek 发一轮请求

上节课你写过 `model.Complete(ctx, req)`。先猜一下，当你把 `model` 换成 DeepSeek 时，哪一行代码真正发出了 HTTP 请求？本课结束时你能在代码中找到它，也能从请求体解释模型看到了哪些信息。

## 1. 先跑通，不需要密钥

从仓库根目录运行。项目已在 [go.mod](../../go.mod) 锁定 [OpenAI Go SDK v4.16.1](https://github.com/openai/openai-go/tree/v4.16.1)。首次构建可能需要下载 Go 依赖。

```powershell
cd backend/investigator
go run ./cmd/l1
go run ./cmd/l1 --tools
```

两次都通过 SDK 发送 HTTP 请求，收件人是本机临时服务器。它根据有没有工具声明返回预设的 JSON，不运行真实模型。程序打印本机实际收到的请求体和转换后的结果，不打印凭据或完整的云端响应。

| 对照项 | 第一次 | 第二次 |
|---|---|---|
| 模型名和用户问题 | 相同 | 相同 |
| 允许申请的工具 | 无 | `http_overview` |
| 模拟的 `finish_reason` | `stop` | `tool_calls` |
| 结果 | 一段文字 | 调用 ID 为 `c1` 的工具申请 |
| 实际查询运维数据 | 0 次 | 0 次 |

这里特意让两个变量保持不变，只改变工具声明。真实模型可能在拿到工具声明后直接回答，也可能申请调用工具。

## 2. 理解 HTTP 层

在云端模式，Go 程序向 [DeepSeek 的 OpenAI 兼容接口](https://api-docs.deepseek.com/) 发送一个 HTTPS POST。SDK 把 Go 结构体序列化为 JSON，把凭据放到请求头，并把响应解析成 Go 结构体。使用 OpenAI 的 SDK 连接 DeepSeek 时，你需要的是 DeepSeek 的密钥。

```http
POST /chat/completions HTTP/1.1
Host: api.deepseek.com
Authorization: Bearer <占位符>
Content-Type: application/json

{
  "model": "deepseek-flash",
  "messages": [
    {"role": "system", "content": "缺少证据时请说明。"},
    {"role": "user", "content": "示例应用最近五分钟有 5xx 吗？"}
  ],
  "max_tokens": 128,
  "thinking": {"type": "disabled"}
}
```

这份简化请求只包含问题，模型没有收到监控数据。`system` 说明回答要求，`user` 提出本轮问题。工具权限仍由 Go 代码控制。`max_tokens` 限制生成的 token 数，一个 token 可能对应一个字、词的一部分或标点。它不控制 HTTP 超时。L1 采用非流式调用，等整份响应返回后再读结果。

## 3. 看懂最小 SDK 调用

下面是教学用的调用片段，省略了凭据校验、超时与错误处理。仓库里可以运行的版本在 [config.go](../../internal/agent/providers/chat/config.go) 和 [provider.go](../../internal/agent/providers/chat/provider.go)。先看每一段的职责。

```go
service := openai.NewChatCompletionService(
    option.WithBaseURL("https://api.deepseek.com"),
    option.WithAPIKey(key),
    option.WithMaxRetries(0),
)

params := openai.ChatCompletionNewParams{
    Model: "deepseek-flash",
    Messages: []openai.ChatCompletionMessageParamUnion{
        openai.UserMessage(question),
    },
    MaxTokens: openai.Int(128),
}

reply, err := service.New(ctx, params,
    option.WithJSONSet("thinking.type", "disabled"),
)
```

1. `NewChatCompletionService` 建立一组配置。选择这个窄接口可以避免自动继承 OpenAI 的默认密钥、地址和额外请求头。创建服务时尚未请求模型。
2. `Messages` 是按顺序排列的消息切片。`openai.UserMessage` 把字符串包装成一条带角色的消息。`openai.Int` 把整数包装为 SDK 的可选参数，区分未设置和显式设置的值。
3. `service.New` 才会发出请求。SDK 在 Base URL 后拼接 `chat/completions`。[DeepSeek 的思考开关](https://api-docs.deepseek.com/guides/thinking_mode/) 通过 `option.WithJSONSet` 写入请求体。这里关闭思考，先练习普通消息和工具申请。
4. 先处理 `err`，检查 `choices` 的数量和 `finish_reason`，再读取 `choices[0].message`。直接访问空切片的第一个元素会触发 panic。模型可能返回文字、工具申请或被长度上限截断的输出。缺少完整用量时 `UsageKnown=false`。

## 4. 亲手填三行

打开 [practice_test.go](practice_test.go)，只改 `yourParams` 函数。先在 `backend/investigator` 运行以下命令，空白版本会给出三个提示。每写完一行就重跑一次，观察打印的 JSON 如何变化。

```powershell
go test -count=1 -v ./cmd/l1 -run '^TestSDKPractice$' -practice
```

| 你来写的字段 | 想在 JSON 中看到什么 |
|---|---|
| `p.Model` | `"model":"deepseek-flash"` |
| `p.Messages` | 一条用户消息，把传入的 `question` 用 `openai.UserMessage` 包装后追加到切片 |
| `p.MaxTokens` | `"max_tokens":64`，练习刻意使用和演示不同的上限 |

测试会换两个问题，检查你的代码有没有写死问题内容。这个练习只序列化参数，不发 HTTP 请求。普通 `go test ./...` 跳过个人练习。

## 5. 对照 AgentForge 的接口

```text
request.go 组装 agent.CompletionRequest
  → main.go 调用 model.Complete
  → provider.go 的 requestParams 转换成 SDK 参数
  → p.service.New 发出一轮请求
  → response 提取 agent.CompletionResponse
```

查看 [request.go](request.go) 和 [main.go](main.go)，再对照 [L0 的 YourTurn](../../lessons/l0/exercise.go)。这一层隔离了供应商差异。下面两种配置都由本机测试服务器验收，第二列使用合成的 OpenAI 模型名。

| 同一个含义 | OpenAI Chat | DeepSeek Chat |
|---|---|---|
| 正式地址 | `https://api.openai.com/v1/chat/completions` | `https://api.deepseek.com/chat/completions` |
| 读取的环境变量 | `OPENAI_API_KEY` | `DEEPSEEK_API_KEY` |
| 输出上限 | `max_completion_tokens` | `max_tokens` |
| 思考开关 | 不发送 DeepSeek 扩展字段 | `thinking.type=disabled` |

项目内的 `InputSchema` 对应请求中的 `tools[].function.parameters`。返回的 `function.arguments` 是包含 JSON 的字符串，适配器把它转换为 `json.RawMessage`，保留调用 ID。`tool_calls` 只说明模型提出申请。L2 才会验证工具白名单、参数和授权，执行工具并用同一 ID 回填结果。

[测试](../../internal/agent/providers/chat/provider_test.go) 还会模拟限流、重定向、超时、取消、空响应和缺失用量。SDK 默认会重试部分错误。在本课的 429 实验中，关闭前本机服务收到了三次请求，设置 [WithMaxRetries(0)](https://pkg.go.dev/github.com/openai/openai-go/v4/option#WithMaxRetries) 后只收到一次。请求最多等待 30 秒，调用方可以提前取消。

```powershell
go test -count=1 -v ./internal/agent/providers/chat
go test -count=1 ./...
```

## 6. 选做一次真实调用

这一步会把 [request.go](request.go) 中的合成问题发送给 DeepSeek，可能计费。先确认你没有把真实业务信息写进问题。程序只读取 `DEEPSEEK_API_KEY`，缺少密钥就停止，不回退到其他供应商。已经配置该环境变量时只运行 `go run ./cmd/l1 --live`。

没有预先配置时，可从 [DeepSeek 控制台](https://platform.deepseek.com/api_keys) 获取密钥，在 PowerShell 7.1 或更高版本里临时输入。不要把密钥发到聊天、写进源代码或作为命令行参数。以下操作只在原来没有设置该变量时使用。

```powershell
$env:DEEPSEEK_API_KEY = Read-Host "DeepSeek API Key" -MaskInput
try {
    go run ./cmd/l1 --live
} finally {
    Remove-Item Env:DEEPSEEK_API_KEY -ErrorAction SilentlyContinue
}
```

`--live --tools` 也只发送一轮，仍然不执行工具。401 时核对所选供应商的凭据，429 时先停止并检查限流情况。L1 不会读取 `af` 的清单、审计文件或任何服务器信息。
