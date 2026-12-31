# L4.5 · 用 Go 实现长期记忆与 RAG

上次排查商城时，工具读到“API 共 200 次请求，5 次 5xx”。今天你新建一个任务，问“历史上有服务端报错吗？”这两个句子没有共同的错误关键词。我们想找到上次的观测，标明来源，还能在你追问“现在呢？”时重新读取指标。

## 先分清记忆、检索和回答

| 概念 | 负责的事情 | 在本课中 |
|---|---|---|
| Session | 保存一次任务中的对话 | `incident` 与 `followup` 各有自己的历史 |
| [Summary](summary.md) | 压缩同一任务内的旧问答 | 记住 `incident` 第 1 问的事实和第 2 问的假设 |
| 长期记忆 | 让经过选择的资料跨任务复用 | 用户用 `/remember` 发布一问中的工具观测，保留证据引用 |
| Embedding | 将文本映射为一组数 | 把查询和观测分别放进同一套向量坐标 |
| 向量检索 | 给允许读取的候选资料打相关性分数 | 查到 `incident` 第 1 问的 `http_overview · E001` |
| RAG | 检索增强生成，Retrieval-Augmented Generation | 检索历史资料，加入当前请求，再让模型回答 |

长期记忆放在应用管理的数据里，模型权重没有变化。RAG 也可以从手册、代码或工单中检索，检索方式可以是关键词、向量或两者结合。这一课采用向量检索，每条结构化观测天然就是一段独立资料。

## 第一步，跑两个任务

在 `backend/investigator` 目录运行，使用一个新数据库或新任务名。

```powershell
go run ./cmd/l4 --chat kael --db l45.sqlite
```

先准备两条有证据的历史观测，再尝试保存一条猜测。

```text
/new incident demo/shop
查 5xx
/remember
检查采样
/remember
假设：数据库连接池耗尽
/remember
/quit
```

前两次各保存一条，第三次显示“本问没有可保存的工具观测”。如果用户没有执行 `/remember`，其他任务就不能检索这一问。重复保存同一问只更新相同记录。

重新执行上面的 `go run` 命令，用同一用户创建另一个任务。

```text
/new followup demo/shop
/recall 服务端报错
/recall 网关采样
/state
历史上有服务端报错吗？
现在呢？
/state
```

实际运行时应观察到四件事。

| 操作 | 观察到的行为 |
|---|---|
| `/recall 服务端报错` | 相似度 `0.707`，来源 `incident` 第 1 问 `http_overview · E001`，当时 200 次请求中有 5 次 5xx |
| `/recall 网关采样` | 相似度 `0.816`，来源 `incident` 第 2 问 `scrape_status · E001`，实例 3/3、网关 2/2 |
| 历史上有服务端报错吗？ | 第 1 问，未调用工具，引用其他任务的历史观测 |
| 现在呢？ | 第 2 问，重新调用 `http_overview`。固定样本可能得到相同数字 |

两个 `/recall` 只预览，不增加问次。先后两条 `E001` 属于不同问次，完整来源需要任务、问次、工具、证据编号和时间窗口。

最后回到原任务，撤回它分享的全部观测。

```text
/use incident
/forget
/use followup
/recall 服务端报错
/quit
```

检索应显示“未找到相关历史观测”。`/forget` 删除来源任务的检索索引，已经写入其他会话的回答和原始问答仍保留。省略 `--db` 可以在同一个进程内完成实验，退出程序后内存中的记录会消失。

## 第二步，手算一个 Embedding

打开 [vector.go](../../internal/memory/vector.go)。把“文本怎样变成向量”留给实现方。

```go
type Embedder interface {
    Space() string
    Embed(ctx context.Context, text string) ([]float64, error)
}
```

Go 的 `[]float64` 就是一排数字。课堂版 `Metrics` 把含义相近的词归入同一个坐标，出现记 1，未出现记 0。比如“服务端报错”和“5xx”都触发第一维。

| 文本 | 5xx | 请求量 | 采样 | 网关 | 实例 |
|---|---:|---:|---:|---:|---:|
| Q 服务端报错 | 1 | 0 | 0 | 0 | 0 |
| A API 共 200 次请求，5 次 5xx | 1 | 1 | 0 | 0 | 0 |
| B 采样覆盖，实例 3/3，网关 2/2 | 0 | 0 | 1 | 1 | 1 |
| C 网关采样 | 0 | 0 | 1 | 1 | 0 |

用余弦相似度比较向量的方向。点积是对应坐标相乘后相加，长度是各坐标的平方和开根号。

```text
cos(q, x) = (q · x) / (‖q‖ × ‖x‖)

cos(Q, A) = 1 / (1 × √2)  ≈ 0.707
cos(Q, B) = 0 / (1 × √3)  = 0
cos(C, B) = 2 / (√2 × √3) ≈ 0.816
```

这里的 `0.707` 表示两个向量方向的接近程度，不能解读成“故障发生概率为 70.7%”。即使“0 次 5xx”和“5 次 5xx”得到同一个方向，回答时也必须读出原始指标。

`Cosine` 的第二个返回值是 `bool`。垂直的两个向量相似度为零，依然是合法结果。零向量没有方向，维度不一致、无穷值或 NaN 也不参与排序。词表无法表示“现在呢”这样的短句，这时需要上一轮对话辅助判断。

## 第三步，决定允许写入什么

沿 [Remember 与 index](../../internal/adkrun/memory.go) 看写入路径。

```text
用户输入 /remember
    → 检查用户权限与任务范围
    → 找到最近问次中成功的工具结果
    → Go 重建指标文本，保留原始时间和证据号
    → Embed(指标文本)
    → 保存来源引用与向量
```

本课只选取指标观测。用户输入、模型解释、摘要假设和检索到的旧资料都不能单独产生新的工具事实。命中课堂脱敏规则的问答也不会进入索引。仅凭“数据库连接池耗尽”这句话还不能形成可复用的根因结论。

[SQLite 表](../../internal/adkrun/sqlite.go) 中 `af_memories` 的主键是 `(session_id, turn, tool)`。原记录来自 `af_turns`。写入时先在事务外计算向量，提交时再次确认问次未变。原问答删除时外键会清理对应索引。保留期沿用原问答写入后的 30 天，重复保存不会延长。三个月前的观测在这套规则下已经过期。如果以后要保留多年有效的事故复盘，可以另建经过人工审核、带版本和有效期的资料库。

## 第四步，先筛选，再排序

读 [SQLite 检索](../../internal/adkrun/memory_sqlite.go) 和 [内存检索与 rank](../../internal/adkrun/memory.go)。先按用户、授权目标、服务、清单版本、成员、时间窗口长度、保留期筛选，排除当前任务。SQLite 还检查向量空间，并从原工具记录重新核对来源。计算查询向量后，返回前再次核对授权。

为什么要先过滤？假设全库最相似的三条都属于别的用户。先取前三条再排除越权记录，最终结果会为空，实际有权访问的第四条也被漏掉。

本课的向量分支采用精确检索，对每条合格向量计算余弦相似度。课堂阈值为 `0.5`，最终最多返回三条（Top-K）。同分先选观测时间较新的条目，再用任务名、问次和工具名固定顺序。若有 N 条候选、每个向量 d 维，打分约需 N × d 次坐标比较，随后对命中项排序。

[L4.6](retrieval.md) 还会并行考虑关键词命中，按名次融合后再核对具体数字。现在 `/recall` 显示向量、BM25、RRF 和重排四列分数。即使查不到向量，“200”也能通过关键词匹配找回记录。

## 第五步，把命中项交给模型

`/recall` 到这里已经完成了检索。普通提问的 [Ask](../../internal/adkrun/recovery.go) 会继续走下面的路径。

```text
当前提问 → 检索 → TaskContext.Memories → ContextBuilder → ADK → 模型回答
```

[ContextBuilder](../../internal/adkrun/context.go) 将 `related_observations` 放在第一条用户背景消息中，内容是来源任务和观测，向量与分数不会进入提示词。[预算不足时](../../internal/adkrun/budget.go) 优先移除排名靠后的命中项，保留本轮问题和配对的工具消息。历史观测不会进入本次调查的证据账本。

[离线模型](main.go) 用规则识别“历史”“以前”等问法。若上条历史回答只涉及一个指标，追问“现在呢？”会根据引用选择只读工具。模型只接收当前请求，无法直接读数据库。

## 第六步，替换成学习得到的语义向量

五维词表中，坐标含义和同义词都是手工指定的，词表外的表达可能找不到。训练得到的 Embedding 模型可以将语义编码到许多维度中，通常无法给单个坐标起一个直观的名字。查询和文档要使用同一模型和配置。`Space()` 标记这套坐标系统，更换模型或修改词表后需要重新生成索引。

[OpenAI 适配器](../../internal/memory/openai.go) 复用项目的 Go SDK。传入已经配置好的 `openai.EmbeddingService` 和模型名，就可以通过依赖注入替换课堂词表。

```go
embedder := memory.OpenAI{Service: service, Model: modelName}
tasks := adkrun.NewTasks(mainModel, mainName, reader, allow, adkrun.WithEmbedder(embedder))
```

`OpenSQLiteTasks` 同样接受该选项。默认 CLI 全程离线。[适配器测试](../../internal/memory/openai_test.go) 将真实 SDK 请求发给本机 `httptest`，验证请求和响应格式，无法评估在线模型的召回质量。接入云服务后，保存时的指标文本和有候选时的查询会发送给嵌入服务。每次嵌入最多等待 5 秒，不自动重试，嵌入服务的消耗独立于聊天模型的 `Usage`。请先确认数据允许外发，并用实际样本重新评估阈值。演示用户名不具备真实认证能力，SQLite 也是明文文件。

## 第七步，用断点看清边界

```powershell
go test -count=1 -v ./internal/memory
go test -count=1 -v ./internal/adkrun ./cmd/l4 -run '^Test(Memory|ChatLongTermMemory)'
```

1. 在 [Cosine](../../internal/memory/vector.go) 的循环后观察 `dot`、`aa`、`bb`。对照上面的手算结果。
2. 在 [TestMemoryIsolationAndRAG](../../internal/adkrun/memory_test.go) 里查看 `last.Messages`。第 1 条是程序限制，第 2 条含其他任务的指标和出处，第 3 条是当前问题。旧任务的私有问题和模型猜测没有进入新任务。
3. 在 `TestMemoryRechecksAccessAfterEmbedding` 看向量计算期间撤权的情形。预览和主模型都不应收到数据。
