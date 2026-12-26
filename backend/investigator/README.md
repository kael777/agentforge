# Step 9 · 运维 CLI 与只读排障 Agent

[学习计划](../../docs/superpowers/plans/2026-12-25-step-09-agent-engineering-learning.md) · [Step 9 实施计划](../../docs/superpowers/plans/2026-12-26-af-cli-and-agent.md) · [多网关架构](../../docs/agentforge-cli.md)

当前仓库提供 L0。下文的 `go` 命令可以运行，计划中的 `af` 命令尚未实现。

## L0　模型提出调用后，谁去查数据？

**本课目标**　看懂一次模型请求，能独立构造带工具声明的请求，并解释程序在哪一步停下。先用假模型观察协议。L0.5 先把调查目标和状态查询做成离线命令，L1 再接模型 SDK，L2 才执行工具，L3 写循环，L4 用 Google ADK Go 重做同一个例子。

### 1. 跑一次参考版

只需要 Go 1.27.5，使用标准库。无需密钥、Docker、数据库或其他服务。以下命令从仓库根目录开始。

```powershell
cd backend/investigator
go test ./...
go run ./cmd/l0
```

程序会打印请求和回复，最后应看到这句话。

```text
模型请求 1 次，提出 1 个工具调用。程序在执行工具前停止。
```

在终端输出里找到下面三处。这里打印的是项目内部的 Go 消息结构。假模型按预设脚本回复，`usage` 中的零值仅是占位。

| 位置 | 含义 |
|---|---|
| `messages[0]` | 用户想知道最近五分钟登录接口是否恢复 |
| `tools[0]` | 宿主告诉模型可以申请查看采样情况，参数只能是空对象 `{}` |
| `message.tool_calls[0]` | 模型提出一次名为 `scrape_status` 的请求，调用 ID 为 `c1` |

`finish_reason=tool_calls` 表示这一轮停在了工具请求。当前程序没有连接监控系统，也没有返回任何采样数据。以后宿主执行成功后，需要用相同的 `c1` 关联工具结果，并决定是否再请求模型。

### 2. 读代码，再关掉参考版

1. 先读 [reference.go](lessons/l0/reference.go)。找到声明工具的地方和发起模型请求的那一行。
2. 打开 [main.go](cmd/l0/main.go)，找出谁预设了 `c1`。只改提问，预测返回的工具名会不会变。
3. 读 [provider.go](internal/agent/provider.go) 的一轮接口和 [types.go](internal/agent/types.go) 的 `ToolDefinition`、`ToolCall`、`ToolResult`。在 [单轮测试](internal/agent/providers/fake/trace_test.go) 里看为什么预设了两条回复却还剩一条。

```powershell
go test -count=1 -v ./internal/agent/providers/fake -run TestOneTurnOnly
```

### 3. 独立重写

关闭参考版，只改 [exercise.go](lessons/l0/exercise.go) 里的 `YourTurn` 和需要的 import。先运行下面的练习检查。起始状态会提示你完成 `YourTurn`。普通 `go test ./...` 与 CI 默认检查参考版，`-practice` 才会检查你的代码。

```powershell
go test -count=1 -v ./lessons/l0 -practice
```

你的任务是把可申请的工具换成 `http_overview`，让模型可以请求查看 API 流量和错误分布。使用传进来的模型和问题。不要在函数里新建假模型或写死回复。

- [ ] 请求的 `Model` 为 `"fake"`，`Messages` 中只有一条用户消息，内容取自 `question`。
- [ ] 只声明 `http_overview`，写清用途。参数的 JSON Schema 要求 `type` 为 `object`，`properties` 为空对象，`additionalProperties` 为 `false`。
- [ ] 将传入的 `ctx` 交给 `model.Complete`，只调用一次，保留返回的响应和错误。在此停止。
- [ ] 格式化并复测。检查输出中有 `TestTurn/YourTurn`，正常回复、模型错误、调用取消三个用例都通过。

```powershell
gofmt -w lessons/l0/exercise.go
go test -count=1 -v ./lessons/l0 -practice
go test ./...
```

如果修改后无法编译，检查是否还导入了已不用的 `errors` 包。输入结构可查 [消息类型](internal/agent/types.go)，验收细节可查 [turn_test.go](lessons/l0/turn_test.go)。

### 4. 复盘

假设下一课拿到一份合成数据。两个实例中只有一个有采样，可见实例最近五分钟整个 API 共 96 次请求，5xx 为零。请各写一句话。

1. 已经可以确认什么？
2. 为什么还不能确认登录接口恢复？
3. 接下来希望查询哪一份证据？

保留你的代码和三行回答即可评审。没有真实模型请求或生产操作。

## 通过练习后 · L0.5a

下一课只做一个小练习。把 `demo/shop` 拆成环境 `demo` 和应用 `shop`。假设商城的第二个 API 实例从主机 B 迁到 C，值班人查询整个商城时还用哪个名字？先在纸上回答，再跟着 [L0.5a 练习卡](../../docs/superpowers/plans/2026-12-26-af-cli-and-agent.md#l05a) 写第一条 Go 测试。无需先搭 Nginx 或注册模型账号。

## 模块范围

本模块独立于 `backend/api` 与 `backend/ws`。模型协议、假模型和原有五个测试来自归档提交 `f5fde2e`，已更新模块路径。项目不依赖旧分支，归档测试中的文件工具名也只用于模拟消息。L0 不注册任何工具，示例不进入发布包。后续排障场景参考 [Step 7 取证记录](../../docs/logs/step-07-incident.md)。
