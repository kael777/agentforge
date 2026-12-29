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

[practice_test.go 的 yourLoop](../../internal/investigation/practice_test.go) 已包含完整解答，和参考版共用同一套 `session` 方法。第一次阅读可以先运行 3.3 的测试，想独立重写时只需替换 `yourLoop` 的函数体。在 Go 中，`s *session` 是指针，`s.observe` 改过的历史，下次 `s.next` 就能读到。不要在循环里重新创建 `session`。

| 你可以直接调用的方法 | 它替你做什么 |
|---|---|
| `reply, err := s.next(ctx)` | 检查取消和次数、请求一轮模型、核对返回形状 |
| `err := s.observe(ctx, reply.Message)` | 检查工具申请、执行或复用、登记证据、追加申请与结果 |

### 3.1　只写直接回答

```powershell
go test -count=1 -v ./internal/investigation -run '^TestLoopPractice$/^stop$' -practice
```

重写时先用下面的轮廓，自己填写 `stop` 分支的返回值。`yourLoop` 的两个返回值分别是回答字符串和错误，正常回答时错误为 `nil`。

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

### 五分钟实验，最后一轮还能查工具吗？

在 `backend/investigator` 下运行。两个脚本前两轮都申请 `http_overview` 和 `scrape_status`。先看第二轮提供了几个工具，再对比实际读取次数和保留的证据。

```powershell
go test -count=1 -v ./internal/investigation -run '^TestLoopPractice$/^(two_tools|last_turn)$' -practice
```

| 场景 | 模型轮数上限 | 第二轮可用工具 | 实际读取 | 保留证据 | 停止原因 |
|---|---:|---:|---:|---:|---|
| `two_tools` | 6 | 2 | 2 次 | E001、E002 | 第三轮返回 `stop` |
| `last_turn` | 2 | 0 | 1 次 | E001 | 第二轮再次申请工具，触发 `limit` |

一个工具往返至少要给模型两次机会。第一次申请工具，第二次读取结果并回答。把上限设为 2 时，如果第二轮再执行工具，就没有第三轮来读它的结果了。

在 [runner.go](../../internal/investigation/runner.go) 里找两处检查。第一处在 `s.next`，请求前先增加 `ModelCalls`，到最后一轮就清空工具声明。第二处在 `s.observe`，即使脚本仍申请工具，Go 也会在调用 `Gate.Execute` 前返回 `errLimit`。第一次得到的 E001 仍在账本里。

再做一个预测。将 `last_turn` 脚本最后那次工具申请换成正常回答，预算依然为 2，会发生什么？现有测试里已经有这个例子，可以直接验证。

```powershell
go test -count=1 -v ./internal/investigation -run '^TestRunLimitsAndUsage$'
```

### 其他停止条件

| 位置 | 本课规则 |
|---|---|
| [Runner](../../internal/investigation/runner.go) | 每次调查独立创建历史和账本，问题最多 2,000 个字符。只接受单个工具申请，整轮有两个申请时一个也不执行。`stop` 需要非空文本 |
| [Limits](../../internal/investigation/limits.go) | 默认模型最多请求 6 次，含重试。工具最多 5 次申请。可以调低轮数。整次 90 秒、单次模型 20 秒、单次工具 5 秒，采用更早的父级截止时间。传入的模型与工具需响应 `ctx` |
| [Gate](../../internal/investigation/gate.go) | 单次调查内串行执行，只提供两个只读工具。拒绝重复调用 ID、重复参数名和越权工具。多余字段允许一次安全纠错，不读数据，不发证据编号。第三次连续申请同一查询时停止 |
| [Ledger](../../internal/investigation/ledger.go) | 校验结果作用域。参数限 2 KiB，单条带编号的观测限 8 KiB，累计证据限 32 KiB。本课遇到超限停止，保留之前的完整证据 |
| 用量 | 每轮最多请求 1,024 个输出 token。`Usage.ToolCalls` 计入缓存命中和参数纠错。模型漏报用量时 `TokensKnown=false`，小计仅包含已知轮次 |

```powershell
go test -count=1 -v ./internal/investigation
go test -count=1 -v ./cmd/l3
```

[脚本模型测试](../../internal/investigation/runner_test.go) 能精确制造重复 ID、最后一轮还要调用工具等行为。`TestBranchOnObservation` 则固定问题和 Scope，只改第一次观测中的错误数，验证分支确实来自工具结果。命令行演示再验证这几轮历史经过 SDK 后仍然完整。三者都在本地运行，没有验证真实模型的选择质量，没有连接生产环境。

## 第五步，跟踪一次超时重试和重复查询

在 `backend/investigator` 下运行这一个实验。它用 Go 的 `testing/synctest` 推进虚拟时间，20 秒超时和退避等待都可以在本地快速重现。

```powershell
go test -count=1 -v ./internal/investigation -run '^TestBudgetWalkthrough$'
```

| 模型请求 | 发送的消息 | 模型行为 | Go 如何处理 | 剩余请求名额 |
|---|---:|---|---|---:|
| 第 1 次 | 1 条 | `c1` 申请 `http_overview({})` | 读取一次，登记 E001 | 5 |
| 第 2 次 | 3 条 | 等到 20 秒才返回另一条申请 | 丢弃迟到的回复，等待 100 毫秒 | 4 |
| 第 3 次，重试 | 3 条 | `c2` 申请 `http_overview({ })` | 把 E001 配给 c2，不重新读取 | 3 |
| 第 4 次 | 5 条 | `c3` 又申请相同查询 | 连续三次相同，停止并保留 E001 | 2 |

观察中间的两个 **3 条**。超时那次的回复没有进入历史，重试沿用已经确认的对话。只有工具结果成功回填后，消息才从 3 条变为 5 条。

### 1. 预算预扣

读 [reserveModel](../../internal/investigation/limits.go) 和 [completeOnce](../../internal/investigation/runner.go)。在调用 `Complete` 前先检查父任务和预算，随后预扣一次请求名额。即使调用方没等到回复，服务端也可能已经处理了请求，所以失败不退还名额。等待期间取消则不会扣下一次。

本例的 `ModelCalls=4` 已包含 `ModelRetries=1`。`ToolCalls=3` 统计经过 ID 检查的三次申请，其中一次读取、一次缓存命中、一次因连续重复被拦截。单次调查的请求名额和供应商账单要分开看。任何一次没有上报用量，`TokensKnown` 就会保持 `false`，已知 token 小计无法代表总费用。

### 2. 超时重试

默认超时即停。实验在 Go 侧显式开启一次重试，模型无法通过参数修改限制。

```go
req.Limits.MaxModelRetries = 1
```

[next](../../internal/investigation/runner.go) 只对单次模型请求的 `context.DeadlineExceeded` 启动重试。多个对话轮次共享同一个重试额度，最多两次，依次等待 100、200 毫秒。每次尝试从调查的父 context 创建新的超时，整次调查的倒计时持续进行。最后一个请求名额即使用于重试，也只能收尾。

父任务取消、总时限到期、限流、普通错误、工具超时及输出截断均不触发这项重试。[SDK 配置](../../internal/agent/providers/chat/config.go) 关闭了自动重试，避免一次 `Complete` 在 SDK 内部再次重发。将来如果接入重启、部署等写操作，超时后要先确认实际状态和幂等保障，不能沿用这条模型重试规则。

### 3. 重复工具调用

[Gate](../../internal/investigation/gate.go) 在单次调查的固定范围内维护两份记录。

- `ids` 记录已经接收的调用 ID。同一个 `c1` 再次出现，即使换了工具也会以 `repeated_id` 停止，避免申请和结果配错。
- `cache` 用工具名和规范化参数查找已成功登记的观测。先拒绝重复的顶层参数名，再统一空白和顶层字段顺序。L3 的两个工具只接受空对象。新 ID 可以复用原证据，连续第三次申请相同查询时以 `repeated_query` 停止。换一个查询会重新计算连续次数。新调查会创建全新的 Gate。

用下面的测试进一步核对取消、名额耗尽、重复 ID 和切换查询的行为。

```powershell
go test -count=1 -v ./internal/investigation -run '^Test(ModelRetryBudget|Retry.*|Repeated.*|QueryStreak.*)$'
```
