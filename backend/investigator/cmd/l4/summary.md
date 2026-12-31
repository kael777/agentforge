# L4.4 · 用 Go 实现增量摘要

第 1 问查到了 200 次请求中有 5 次 5xx。第 2 问提出“假设：发布后连接池紧张”。后面一直在检查采样覆盖。到第 7 问，最近四轮只剩采样，第一问的目标还在，但最近一次观测已经换了。怎样找回当时的数字，又避免把猜想当成根因？

[上一课](context.md) 的 `ContextBuilder` 负责组装消息。这一课增加 `Summarizer`，让已经离开原文窗口的记录也能为后续问题提供背景。先跟着同一个例子看四段代码。

## 第一步，算一次请求还能装多少内容

Token 是模型分词器处理文本的单位。同一句中文用不同的分词器可能得到不同数量的 Token。问次只能说明交互了几次，无法说明一次请求有多长。一次工具返回的长 JSON 就可能比前几轮问答加起来还长。

[TokenBudget.measure](../../internal/adkrun/budget.go) 在每次模型请求前算一次，包括工具返回后的下一次请求。课堂默认值如下。

```text
窗口 8192 − 预留回答 1024 − 安全余量 512 = 输入上限 6656
输入 = 系统指令 + 任务背景（含摘要）+ 历史问答 + 本轮提问及工具链 + 工具声明
```

离线按消息和工具声明序列化后的 UTF-8 字节数估算，一个字节暂算一个单位。中文在这个算法下会偏贵。这些参数用于观察控制流，无法精确预测实际模型的分词和协议开销。接入特定模型时可在 `measure` 中换用对应分词器，用返回的 `Usage` 复核消耗。L3 的调用次数预算仍然独立生效。

读 [summaryPlan.build](../../internal/adkrun/budget.go) 时留意两个条件。

1. 最多保留四组完整的历史问答。即使消息很短，超出四轮的旧记录也要进入摘要。
2. 估算值达到输入上限的 80%（默认 5325）就尝试提前压缩，从最老的一组开始，每次重算，尽量保留最近一组。超过硬上限时连最后一组也可以压缩。即使全部旧问答都处理完仍超限，就返回 `ErrContextBudget`，停止这次发送。

本轮提问、工具申请和对应结果始终在一起。只删掉工具申请会令结果失去调用 ID 对应的来源。不要为了节省预算在 JSON 中间截断。

## 第二步，只处理刚离开窗口的问答

打开 [summary.go](../../internal/adkrun/summary.go)，先看接口。

```go
type Summarizer interface {
    Summarize(ctx context.Context, previous Summary, delta []SummaryTurn) (Summary, error)
}
```

- `ctx` 控制取消和截止时间。`previous` 是上次成功提交、仍能找到来源的摘要。
- `delta` 是这次需要压缩的完整问答，已经按用户和任务隔离并经过课堂脱敏。每批最多四问。
- 返回值是候选摘要。`Through` 表示已处理到哪个成功问次，允许中间存在失败留下的空号。它和 `TaskState.Turns` 含义不同。

假设对话很短，没有提前达到阈值。第 6 问有五组旧问答，第 1 问必须离开窗口。

| 正在处理 | 旧摘要覆盖到 | 交给摘要器的增量 | 交给主模型的历史原文 |
|---|---|---|---|
| 第 5 问 | 无 | 无 | 第 1～4 问 |
| 第 6 问 | 无 | 第 1 问 | 第 2～5 问 |
| 第 7 问 | 第 1 问 | 第 2 问 | 第 3～6 问 |

第 7 问还能看到第 1 问的事实，因为 `previous` 参加了合并。整个第 1 问的原始对话不再作为增量发送。工具返回后再次构造请求，同一批问答也不会重复压缩。目标和最近观测仍由 `TaskContext` 单独提供。

`ExtractiveSummarizer` 默认离线保留最近四条事实和三条假设。显式以“假设：”或“假设:”开头的问答才会提取假设，每问至多一条，正文最长 120 个字符。普通讨论和更早的条目可能丢失，原始记录有独立的保留期。这个取舍保证摘要长度有界。

## 第三步，在 Go 里核对事实

假如助手说“50 次 5xx [E001]”，但工具返回的是 5，检索到 `E001` 仍不足以证明 50。把事实和假设分成两个字段，分别做校验。

1. [observations](../../internal/adkrun/context.go) 只从成功工具记录提取指标，核对任务绑定、成员、清单版本和窗口长度。[MetricSummary](../../internal/evidence/types.go) 从已知字段重新生成数字。`*int` 可以区分 `0` 和缺失字段，后者不能当成零次错误。
2. `candidates` 合并旧摘要和增量中的可用条目。`validateSummary` 只接受有序的子集，逐条核对问次、工具、证据 ID、起止时间和指标文本。`E001` 在每问中都可以重新出现，引用时需要带上问次。
3. `summaryState.advance` 把切片复制后交给摘要器。Go 按值传参时切片仍可能共享底层数组，先复制才能防止候选结果改动核验依据。
4. 假设只允许选取已有原句，不能提升为工具事实。这里验证的是与历史数据一致，无法证明监控准确或故障因果。询问“现在呢？”仍要读取本轮工具。

可选的 [ModelSummarizer](../../internal/adkrun/model_summary.go) 让模型选择有价值的来源。它只有两条消息，没有工具。允许的回复形如下面的 JSON。

```json
{"through":2,"facts":[{"turn":1,"tool":"http_overview","id":"E001"}],"hypotheses":[2]}
```

Go 根据引用重建事实。两个数组都必须显式返回，没有选中条目时填 `[]`。编造引用、重复写入 `id`、额外添加结论字段、发起工具调用或错误地跳过问次都会导致校验失败。模型仍可能遗漏重要条目。测试使用脚本模型，不需要密钥。程序中可以把下面的选项传给 `NewTasks` 或 `OpenSQLiteTasks`，其中 `provider` 和 `modelName` 由宿主提供。

```go
opt := adkrun.WithSummary(adkrun.SummaryOptions{
    Summarizer: adkrun.ModelSummarizer{Model: provider, Name: modelName},
})
tasks := adkrun.NewTasks(mainModel, mainName, reader, allow, opt)
```

模型摘要单次预留 512 个输出 Token，超时 10 秒，不自动重试。任务内的摘要和主回答[共用本轮调用次数与用量账本](../../internal/investigation/runner.go)，至少给主模型留一次回复机会。已发出的摘要请求即使未通过校验也计入次数。启用真实提供商会把筛选过的旧记录发给它，请只使用允许发送的数据。

## 第四步，等整问成功再保存进度

[内存路径](../../internal/adkrun/session.go) 在任务锁内提交本轮结果。[SQLite 路径](../../internal/adkrun/recovery.go) 在 `af_turns.events` 的 `summary_refs` 里只保存进度和来源引用，跟本轮回答一起提交。取消、摘要校验失败、主回答失败或数据库提交失败时，下一次从上次成功的进度继续。

[loadSummary](../../internal/adkrun/checkpoint.go) 恢复时按任务读取引用的原记录，过期的事实和假设不会因反复摘要而续期。未压缩的老数据库记录较多时，先在本地小批回填。恢复过程不会重放历史工具。

## 跑一次，再重启

在 `backend/investigator` 目录使用新任务名运行。省略 `--db` 也可以练习，但退出后会丢失任务。

```powershell
go run ./cmd/l4 --chat kael --db l44.sqlite
```

```text
/new shop demo/shop
查 5xx
假设：发布后连接池紧张
检查采样
现在呢？
再查一次
/summary
查采样
/summary
/quit
```

第一次查看会显示“暂无已提交的摘要”，第二次显示“摘要覆盖至第 1 问”。重新执行同一条 `go run` 命令，输入下面几行。

```text
/use shop
现在呢？
/summary
/state
/quit
```

此时应看到下列三行，`/state` 显示已提问 7 次。`/summary` 只查看已提交内容，不增加问次，也不请求模型。

```text
摘要覆盖至第 2 问
  事实 · 第 1 问 · http_overview · E001 · 截至 2026-12-26T10:15:00Z · API 共 200 次请求，5 次 5xx
  假设（未核实） · 第 2 问 · 发布后连接池紧张
```

## 用测试跟踪一次增量更新

```powershell
go test -count=1 -v ./internal/adkrun ./cmd/l4 -run '^Test(TokenBudget|Summary|IncrementalSummary|ModelSummarizer|ChatSummary)'
```

推荐在 [TestSummaryRetryAndExpiry](../../internal/adkrun/summary_test.go) 的 `batches = append(...)` 处打断点。每一对数字分别是旧摘要覆盖的问次和新输入的问次。预期依次得到 `(0,1) → (0,1) → (1,2)`。第一次被取消，所以第二次仍需处理第 1 问。只有在成功后，第三次才可以跳过它。
