# L3 · 从一次工具调用到 Agent Loop

## 第一步，先看第二轮为什么会不同

在 `backend/investigator` 下执行。两次都问同一个问题，使用同一个商城的合成数据。

```powershell
go run ./cmd/l3 --window 5m demo/shop
go run ./cmd/l3 --window 15m demo/shop
```

> API 有多少请求和 5xx？如果有 5xx，再查实例和网关的采样覆盖。

| 模型请求 | 5 分钟样本 | 15 分钟样本 |
|---|---|---|
| 第 1 轮，只有用户问题 | 申请 `http_overview` | 申请 `http_overview` |
| Go 查询并回填 E001 | 96 次请求，0 次 5xx | 200 次请求，5 次 5xx |
| 第 2 轮，模型读到 E001 | `stop`，回答问题 | 申请 `scrape_status` |
| Go 查询并回填 E002 | 已结束 | 有样本的实例 3/3，网关 2/2 |
| 第 3 轮，模型读到两份结果 | 已结束 | `stop`，回答问题 |

**模型用上轮的观测选择下一步，Go 决定这一步能否执行。** 本课用 OpenAI Go SDK 访问本机 `httptest` 服务。模型的选择规则写在[模拟端](simulator.go)，它只能读实际收到的消息。你可以找到 `api.Errors5xx > 0` 这一行。这个判断取决于问题的后半句。换成只问请求总数的任务，就不一定需要查覆盖。通用的循环无需知道 5xx 是什么。

采样覆盖只表示这个窗口里有样本。不能凭它推断没有丢样，也不能根据最近 5 分钟的 0 次错误就断言故障已恢复。本课只展示回答草稿，事实引用的核验留到 L6。

## 第二步，跟踪 Go 手里的三份状态

[L2 的 RoundTrip](../../internal/investigation/turn.go) 固定调用两次 `Complete`。把它放到 15 分钟的例子里，第二轮会报 `L2 expects a final text answer`。L3 在每轮响应之后都可以作出相同的选择。

```text
取一轮模型回复
  ├─ stop        → 返回回答草稿
  ├─ tool_calls  → 校验整轮 → 执行或复用 → 追加两条消息 → 回到开头
  └─ 截断或出错  → 停止，带回已登记的证据和错误
```

1. **历史**让模型知道查过什么。`Complete` 的每一次请求都显式带上 `Messages`。第一次有 1 条，第二次有 3 条，第三次有 5 条。只追加结果会丢掉发起申请的那条消息。
2. **证据账本**让 Go 保留已经拿到的数据。`c1` 关联这一轮申请和响应，`E001` 标识一份观测。同一查询用新的 `c2` 再问一次，可以用 `c2` 回填已有的 `E001`。复用证据时不再访问数据源。
3. **预算**让 Go 可以独立停止。每次调用前先预留名额，失败也计数。第六轮取消工具声明，执行入口也会拒绝新增申请。只从请求里删掉 `tools` 还不够。

```text
第 1 轮发给模型    user
第 2 轮发给模型    user | assistant(c1) | tool(c1, E001)
第 3 轮发给模型    user | assistant(c1) | tool(c1, E001) | assistant(c2) | tool(c2, E002)
```

## 第三步，亲手写循环

只改 [practice_test.go 的 yourLoop](../../internal/investigation/practice_test.go)。它与参考版共用同一套 `session` 方法。在 Go 中，`s *session` 是指针，`s.observe` 改过的历史，下次 `s.next` 就能读到。不要在循环里重新创建 `session`。

| 你可以直接调用的方法 | 它替你做什么 |
|---|---|
| `reply, err := s.next(ctx)` | 检查取消和次数、请求一轮模型、核对返回形状 |
| `err := s.observe(ctx, reply.Message)` | 检查工具申请、执行或复用、登记证据、追加申请与结果 |

### 3.1　只写直接回答

```powershell
go test -count=1 -v ./internal/investigation -run '^TestLoopPractice$/^stop$' -practice
```

先观察占位错误。把占位返回替换为下面的轮廓，自己填写 `stop` 分支的返回值。`yourLoop` 的两个返回值分别是回答字符串和错误，正常回答时错误为 `nil`。

```go
reply, err := s.next(ctx)
if err != nil {
    return "", err
}
switch reply.FinishReason {
case agent.FinishReasonStop:
    // 用 reply.Message.Content 返回模型给出的文字。
}
return "", errResponse
```

### 3.2　允许再问一轮

```powershell
go test -count=1 -v ./internal/investigation -run '^TestLoopPractice$/^(one_tool|two_tools)$' -practice
```

把请求和整个 `switch` 放进 `for { ... }`。把末尾的 `return "", errResponse` 移入 `default` 分支。新增 `case agent.FinishReasonToolCalls`，调用 `s.observe(ctx, reply.Message)` 并检查错误。失败时返回空字符串和错误。成功时让程序走到循环末尾，自然会开始下一轮。

Go 的 `switch` 匹配一项后默认离开 `switch`。`return` 会退出整个函数。如果工具一成功就 `return`，模型就看不到这次查询的结果了。

### 3.3　让异常也能退出

加入 `case agent.FinishReasonLength`，返回空字符串和 `errLength`。保留未知原因的 `default`。确认两个方法的错误都直接返回，最后跑全部 7 关。

```powershell
go test -count=1 -v ./internal/investigation -run '^TestLoopPractice$' -practice
```

普通 `go test ./...` 会跳过个人练习。完成之后再对照 [runner.go 的 session.loop](../../internal/investigation/runner.go)。每次继续的唯一路径是成功回填一次工具结果，包括允许模型改正参数时的安全错误反馈。

## 第四步，读懂限制为什么要放在 Go 里

| 位置 | 本课规则 |
|---|---|
| [Runner](../../internal/investigation/runner.go) | 每次调查独立创建历史和账本，问题最多 2,000 个字符。只接受单个工具申请，整轮有两个申请时一个也不执行。`stop` 需要非空文本 |
| [Limits](../../internal/investigation/limits.go) | 默认模型最多 6 轮，工具最多 5 次申请。可以调低轮数。整次 90 秒、模型 20 秒、工具 5 秒，采用更早的父级截止时间。传入的模型与工具需响应 `ctx` |
| [Gate](../../internal/investigation/gate.go) | 单次调查内串行执行，只提供两个只读工具。拒绝重复调用 ID、重复参数名和越权工具。多余字段允许一次安全纠错，不读数据，不发证据编号。第三次连续申请同一查询时停止 |
| [Ledger](../../internal/investigation/ledger.go) | 校验结果作用域。参数限 2 KiB，单条带编号的观测限 8 KiB，累计证据限 32 KiB。本课遇到超限停止，保留之前的完整证据 |
| 用量 | 每轮最多请求 1,024 个输出 token。`Usage.ToolCalls` 计入缓存命中和参数纠错。模型漏报用量时 `TokensKnown=false`，小计仅包含已知轮次 |

```powershell
go test -count=1 -v ./internal/investigation
go test -count=1 -v ./cmd/l3
```

[脚本模型测试](../../internal/investigation/runner_test.go) 能精确制造重复 ID、最后一轮还要调用工具等行为。`TestBranchOnObservation` 则固定问题和 Scope，只改第一次观测中的错误数，验证分支确实来自工具结果。命令行演示再验证这几轮历史经过 SDK 后仍然完整。三者都在本地运行，没有验证真实模型的选择质量，没有连接生产环境。
