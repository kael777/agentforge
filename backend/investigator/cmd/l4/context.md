# L4.3 · 用 Go 构建任务上下文

第 1 问是“调查昨晚发布是否导致商城 5xx 升高”。第 2 到第 5 问都在确认采样。等第 6 问问起调查目标，最近四轮只能告诉模型“我们一直在查采样”。

如果把窗口从四轮改成八轮，同样的问题会在第十问出现。这里把**值得保留的任务目标**与**最近的几组原始问答**分开管理。

## 第一步，先分清三个类型

| 名称 | 要回答的问题 | 例子 |
|---|---|---|
| [TaskState](../../internal/adkrun/session.go) | 程序现在管理哪个任务，进度怎样？ | `demo/shop`、`api`、`15m`、已提问 5 次 |
| [TaskContext](../../internal/adkrun/context.go) | 模型接着排障需要哪些背景？ | 第 1 问的调查目标、第 5 问的采样观测 |
| [ContextBuilder](../../internal/adkrun/context.go) | 这一次模型调用实际收到哪些消息？ | 宿主给定的范围、任务背景、最近四轮、本轮问题和工具消息 |

`TaskState` 是 `/state` 使用的运行状态快照。问次中也包含已接收后中断的提问。`TaskContext` 取自已完成、允许回顾的问答。一条问题在执行中失败，计数可能增加，原来的目标和历史观测仍然不变。把它们拆开，可以分别测试这两条规则。

另外，Go 的 `context.Context` 负责本次调用的取消、截止时间等控制信号。这里的 `TaskContext` 是普通的业务数据，不能用来授予工具权限。

## 第二步，决定什么值得记住

```go
type TaskContext struct {
    Memories     []MemoryHit
    Summary      *Summary
    Goal         string
    GoalTurn     int
    Observations []HistoricalObservation
}
```

- `Goal` 保存首个成功完成的提问，`GoalTurn` 指明来源。不再调用一个模型猜测用户意图。开始练习时请把目标写在第一问，换目标时新建任务。
- `Memories` 只为本次请求提供[跨任务检索](memory.md)得到的历史资料。当前示例没有手动分享过观测，因此这个字段为空。
- `Observations` 只保留最近一次成功取得证据的问答中的结构化观测，每种工具最多一条。没有调用工具的追问不会清空上一次观测。
- 原始证据由工具产生。[MetricSummary](../../internal/evidence/types.go) 只提取已知指标，记录来源工具、问次、证据编号和起止时间。昨天的 `E001` 和今天的 `E001` 可能是不同观测，所以引用时要说明问次。
- 问答命中课堂脱敏规则时，两段文字一起遮盖。目标如果已被遮盖或过期，会显示没有可回顾的目标。规则无法识别所有敏感信息，练习请使用模拟数据。

## 第三步，沿一次请求读代码

从 [Tasks.Ask](../../internal/adkrun/session.go) 或 [SQLiteTasks.Ask](../../internal/adkrun/recovery.go) 开始。

1. `refresh` 检查当前授权和清单，得到本轮实际生效的 `ops.Scope`。它决定允许访问哪个应用、服务和时间窗口。
2. [invoke](../../internal/adkrun/runner.go) 把范围和历史背景交给 `ContextBuilder`。这里用的是 Go 结构体和值接收者。构建消息不需要数据库连接，也不会发出模型请求。
3. 每次 ADK 请求模型，[bridge.GenerateContent](../../internal/adkrun/model.go) 都先转换 ADK 事件，保留完整的历史问答与本轮配对的工具消息。`Build` 从最后一条用户提问往前最多留四组问答，前置两条消息。复制工具数据时使用 [Message.Clone](../../internal/agent/types.go)，避免改写新请求时影响原数据。
4. 工具返回后再次调用模型，在末尾追加本轮申请和结果，重新核算预算。空间不足时可以继续压缩历史。本轮成功结束后，新的观测才会成为下一问的背景。

预算充足时，第 6 问第一次请求模型共有 11 条消息。

```text
system       宿主限定的只读范围、服务、当前时间窗口、证据规则
user         TaskContext 的 JSON，包含第 1 问目标、摘要和第 5 问的历史观测
user         第 2 问
assistant    第 2 答
...          第 3、4、5 轮完整问答
user         我们最开始想验证什么？
```

为什么把背景放在 `user` 角色？目标来自用户输入，不能提升成系统指令。实际授权仍由 Go 的绑定、读取前的权限检查和工具注册表执行。[L4.4 增量摘要](summary.md) 进一步解释 `Summary` 如何保存离开窗口的历史事实与待验证假设。目标、最近观测和增量摘要都限定在当前任务内。

## 第四步，观察重启前后

在 `backend/investigator` 运行。用一个新的任务名，首轮把调查目标写完整。

```powershell
go run ./cmd/l4 --chat kael --db l43.sqlite
```

```text
/new release demo/shop
调查昨晚发布是否导致商城 5xx 升高
检查采样覆盖
网关呢？
有哪些实例？
再查一次采样
/state
/quit
```

从同一目录重跑刚才的 `go run` 命令，再输入以下内容。

```text
/use release
我们最开始想验证什么？
上次查到什么？
现在呢？
/quit
```

| 问次 | 期望输出 | 观察重点 |
|---|---|---|
| 6 | 第 1 问的目标是调查昨晚发布是否导致商城 5xx 升高 | 第一轮已经滑出四轮窗口 |
| 7 | 历史观测，来源为第 5 问 `scrape_status`、`E001` 和时间 | 不重新查工具 |
| 8 | `scrape_status` | 重新取数，固定样本可能得到相同数字 |

[离线模型](main.go) 用几条规则识别上面的问法，只能看到发给模型的消息。它没有读取数据库的权限，也无法判断发布是否真的导致了错误。省略 `--db` 时可在同一进程内连续提问，退出后不保留历史。

内存模式在任务锁内更新背景。SQLite 模式使用 [af_context_refs](../../internal/adkrun/sqlite.go) 保存来源问次，和原问答在同一事务内提交。恢复目标和最近观测最多额外定位两轮，摘要另按引用读取，复用 `af_turns` 的 30 天保留期。L4.2 的数据库初次打开时会按现有记录补建引用。若旧库曾清理过更早的问答，最多能找回仍在库里的最早记录。

## 第五步，用测试看模型收到的内容

```powershell
go test -count=1 -v ./internal/adkrun -run '^Test(ContextBuilder|GoalSurvivesWindow|TaskContextOnWire|TaskGoalPrivacy|SQLiteUpgrade)'
go test -count=1 -v ./cmd/l4 -run '^TestChatRemembersGoalAndEvidence$'
```

建议在 [TestGoalSurvivesWindow](../../internal/adkrun/context_test.go) 的 `calls := m.Requests()` 后打断点。`calls[6]` 是第 6 问调用工具之前的请求，`calls[7]` 是工具返回后的请求。第一问调用过两次模型，所以模型调用序号和问次不同。检查两次请求的前两条消息和最后两条消息，就能看到背景保持不变、本轮证据追加到末尾的过程。
