# L4 第一课 · Google ADK Go 接手循环

本课用 Google ADK Go v2.11.0、内存会话和本机模拟模型查询离线指标。首次构建会下载 Go 依赖。运行时不需要密钥，不连接生产，不执行重启。参考 [ADK Go 入门](https://adk.dev/get-started/go/) 和 [事件循环](https://adk.dev/runtime/event-loop/)。

## 一、重启超时后，为什么要查原操作？

**幂等性**描述同一个请求执行一次或多次，对目标产生的预期效果是否相同。返回文本和执行日志可以不同。这个定义也见 [RFC 9110 第 9.2.2 节](https://www.rfc-editor.org/rfc/rfc9110.html#section-9.2.2)。

| 请求 | 执行一次 | 连续执行两次 | 判断 |
|---|---|---|---|
| 将期望副本数设为 3 | 3 | 3 | 幂等 |
| 在现有 2 个副本上增加 1 个 | 3 | 4 | 不幂等 |
| 立即重启 api-01 | 重启一次 | 可能再中断一次 | 默认不幂等 |

重启之后进程都是 running，单看这个字段会漏掉第二次中断。将来做写操作时，可以采用以下协议。它是设计示例，本课没有接入写工具。

1. 用户授权一次重启。宿主为这次意图生成 `op-42`，在持久操作表中原子登记调用方、操作 ID、目标、参数摘要和执行状态。只有首次登记成功的一方能开始执行。
2. 服务器完成重启，但响应丢失。调用方还不知道结果。它用原来的 `op-42` 查询执行记录，必要时结合进程启动时间、实例代次等核实。
3. 若同一个 ID 对应的内容不同，拒绝请求。已成功则复用结果，仍在执行就等待。副作用可能已发生但记录尚未更新时，保留未知状态，先核实再决策。
4. 用户明确要求再重启一次，创建新的操作 ID。对目标和动作做永久去重会误拦这次合法操作。

| 标识 | 归谁管理 | 用途 |
|---|---|---|
| `c1` | 工具调用协议 | 把一次申请与它的结果配对 |
| `E001` | 调查账本 | 标识当前调查中的一份观测 |
| `op-42` | 将来的写操作执行端 | 跨超时、重试、进程重启识别同一次操作意图 |

L3 的缓存限于同一次只读调查。ADK 的内存 Session 也会随进程退出消失。两者都不能代替持久化的写操作记录。若执行端没有幂等保障，单靠客户端生成 ID 无法保证副作用只发生一次。

## 二、观察 ADK 调度的事件

在 `backend/investigator` 目录运行。

```powershell
go run ./cmd/l4 demo/shop
go run ./cmd/l4 demo/blog
```

商城的输出如下。换成博客后，计数应变为 37 和 0。

```text
[FunctionCall] c1  http_overview
[FunctionResponse] c1  http_overview
[FinalResponse] API 共 200 次请求，5 次 5xx。[E001]
模型 2 次，工具申请 1 次，证据 1 份
```

注意 **三条事件只对应两次模型调用**。中间的 FunctionResponse 来自 Go 工具。第一次模型回复请求工具，第二次模型回复使用结果。本地模型没有读取器，只能从历史里取得计数。

### 和手写循环逐步对照

| 步骤 | L3 手写 | L4 ADK Go |
|---|---|---|
| 谁决定何时再次问模型 | `Session.loop` 中的 `for` | `llmagent` 调度步骤，`Runner.Run` 提供事件流 |
| 谁调用模型 | `s.next` | ADK 调用 `model.LLM.GenerateContent`，适配器再交给同一个 Go 模型调用层 |
| 工具如何执行 | `s.observe` 调用共享 Gate | `functiontool.New` 包装 Go 函数，ADK 分发，函数仍通过共享 Gate |
| 谁维护对话 | `AppendResult` 追加申请和结果 | ADK 的会话服务保留事件，适配器将历史换成项目消息格式 |
| 怎样拿到回答 | 判断 `FinishReasonStop` | 遍历事件，先检查错误，再读取最终文本 |

[手写代码](../../internal/investigation/runner.go) 的循环每走一次都会主动请求模型。[ADK 版本](../../internal/adkrun/runner.go) 的 `for ev, err := range runtime.Run(...)` 消费事件。看到 FunctionCall 时只观察，不要手动再执行一遍工具。

**框架之外的责任**包括授权范围、整轮检查、请求预扣、重复调用检测和证据登记。原始 JSON 在转为 map 后可能丢失重复键，所以 [模型适配器](../../internal/adkrun/model.go) 先调用宿主检查，再把允许的一次申请交给 ADK。遇到强制停止的工具错误，[工具适配器](../../internal/adkrun/tools.go) 用 `context.WithCancelCause` 保留原始停止原因。

## 三、四个填空

打开 [practice_test.go](../../internal/adkrun/practice_test.go)，只替换标有 ① 到 ④ 的四个 `nil`。每次从当前函数的两个形参里选一个，先读类型，再看字段名。

| 空位 | 问题 | 需要的类型 |
|---|---|---|
| ① | 哪个对象能接收历史并生成下一条回复？ | `model.LLM` |
| ② | 哪个值包含已经包装好的只读工具？ | `[]tool.Tool` |
| ③ | Runner 从哪个构建好的 Agent 开始？ | `agent.Agent` |
| ④ | 哪个服务负责记录本次会话的事件？ | `session.Service` |

```powershell
go test -count=1 -v ./internal/adkrun -run '^TestADKPractice$' -practice
```

先运行一次，按提示从 ① 开始填写。每改一处可以重跑同一条命令。四处完成后，测试会真的创建 ADK Agent 和 Runner，并验证两次模型调用、一次数据读取、一份证据。普通 `go test ./...` 会跳过个人填空。

## 四、验证框架替换有没有改变行为

```powershell
go test -count=1 -v ./internal/adkrun ./internal/investigation
```

`TestRuntimeParity` 把同一份脚本分别交给两条路径，比较模型实际收到的历史、声明和最终调查结果。`TestTwoCallsExecuteNeither` 检查整轮有两次工具申请时读取次数为零。其他测试覆盖重复键、重复 ID、额外参数、缓存、最后一轮与取消。

当前骨架只演示单 Agent、非流式、每轮最多一次工具申请。这里的 ADK 使用本地模型适配器，尚未试验 ADK 自带的 OpenAI 模型适配器，也没有测试真实模型的决策质量。

## 下一课

[L4.1 多轮对话与任务隔离](sessions.md) 用同一个 ADK 会话服务保存三条独立的任务历史。运行 `go run ./cmd/l4 --sessions` 观察最后一句“现在呢？”会触发哪个工具。

[L4.2 从 SQLite 恢复对话](persistence.md) 用两个进程模拟争用同一任务，验证崩溃接管和旧实例迟到时的写保护。

[L4.3 任务上下文与消息构建](context.md) 让任务目标独立于四轮对话窗口，区分历史观测与新证据。

[L4.4 Token 预算、增量摘要与证据校验](summary.md) 用 `/summary` 查看已压缩的历史，跟踪第 6、7 问的增量和取消后的重试。

[L4.5 长期记忆与 RAG](memory.md) 用 `/remember`、`/recall` 和 `/forget` 练习跨任务检索。手算余弦相似度，再观察模型拿到了哪些历史资料。

[L4.6 混合检索、HNSW 和重排](retrieval.md) 观察同一个正确答案在各路排名中的变化。查看[离线评测](../rageval/README.md)中重排漏掉的故障记录。

[L4.7 从 Chroma 到 pgvector](pgvector.md) 在本机用 SQL 查向量，读懂 Go 的存储边界，再用相同问题对照数据库和内存排名。

[L4.8 真实 Embedding 和记忆同步](index-sync.md) 复用 Chroma 缓存的 MiniLM，观察 SQLite 与 pgvector 之间的延迟、重试、重建和撤回。

[L4.9 记忆索引维护与模型迁移](index-maintenance.md) 让不同 Worker 安全接管，隔离死信，核对真实向量，分批准备新模型后原子切换。
