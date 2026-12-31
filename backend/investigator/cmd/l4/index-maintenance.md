# L4.9 · 索引出错后如何恢复，换模型时怎样保持可读

从 [L4.8](index-sync.md) 留下的一个问题开始。假设 SQLite 有十万条已分享记忆，昨天只有三条发生变化，其中一条的向量损坏。今天打开 CLI 看见“待同步 0”，能否确认所有记忆都能正确召回？

不能。待办只描述本地知道的投递进度。要分别观察本地死信、远端实际内容和当前可用的模型空间。

## 1. 给每种故障一个明确的处理方式

| 现场 | 要保证的行为 | 负责的 Go 代码 |
|---|---|---|
| 只有三条发生变化 | 只投递三个 ID 的最新版本，重复分享复用原向量 | [缓存与写入](../../internal/adkrun/memory_sqlite.go)、[触发器](../../internal/adkrun/projection.go) |
| 一条记录持续失败 | 同批其他记录继续，坏版本隔离后可单独重放 | [投递与死信](../../internal/adkrun/delivery.go) |
| pgvector 丢了一行 | 对比 SQLite 已确认记录，按差异重新排队 | [分页对账](../../internal/adkrun/reconcile.go)、[库内比较](../../internal/vectorstore/compare.go) |
| 从五维词表换到 MiniLM | 新向量分批准备，完整后再切换 | [模型迁移](../../internal/adkrun/migrate.go) |
| 两个 Worker 同时启动 | 领取租约，超时接管，过期确认失效 | [claim 和 Sync](../../internal/adkrun/delivery.go) |

### 增量索引

SQLite 的 `af_turns` 保存原始工具结果，`af_memories` 保存显式分享的引用和向量。问次完成后内容不可变。同一问次、工具、证据 ID 和向量空间再次分享时，Go 复用已验证的向量，避免重复推理。正文、模型或预处理方式发生变化时需要新的来源版本或空间标识。

`af_vector_state` 只记录需要投递的最新版本。重复写入相同内容不会递增版本。版本改变时，旧租约、旧失败次数、旧暂存向量自动失效。局部索引只覆盖 `pending=1` 的行。用 `/sync` 消费变化，用 `/rebuild` 才会整体重新排队。

这里优化的是索引写入。读取仍会先构造已授权快照，沿用 L4.8 的完整性校验和 SQLite 回退。上面的十万条是设计问题，本课没有做十万条压测。

### 死信队列和重试预算

[死信队列](https://docs.aws.amazon.com/AWSSimpleQueueService/latest/SQSDeveloperGuide/sqs-dead-letter-queues.html)隔离重复处理失败的工作，便于检查和重新投递。这里使用 SQLite 的 `af_index_delivery` 持久化每个 ID 当前版本的状态，不需要另起消息服务。

```text
新版本 → 待投递 → 租约已领取 → 成功确认 → 清理投递状态
                     ├─ 单条错误 → 记录次数 → 第 3 次失败进入死信
                     └─ 数据库断连 → 释放批次 → Worker 退避重试

死信 → 修复后 /retry ID 版本 → 重新排队
死信 → 用户撤回 → 旧版本失效 → 新的删除版本优先投递
```

损坏的 JSON、无效向量、版本冲突属于单条问题。三次包含首次失败。数据库断连、取消和超时不消耗单条重试预算。Worker 沿用 2 秒起步、最长 60 秒的退避。达到上限时输出 ID、版本和告警，`/dead` 展示错误分类与时间。没有向外部服务发送告警。死信表不复制正文、密钥或向量。

处理死信时先看类别。`invalid_vector` 需要从可信观测重新生成，最新一问可以在来源任务再次 `/remember`。`version_conflict` 应检查是否恢复过旧备份，先核实哪份数据有效。`/retry` 只重置指定版本的失败记录，不替你修正错误内容。

### 对账与修复

`/check` 对当前文件中已确认的记录做只读核对，包括已撤回的删除标记。按 SQLite rowid 每页 64 条，PostgreSQL 一次比对一页，使用实际写入的 float32 精度。只查看当前文件知道的随机 ID。另一个 SQLite 文件可能共用该实验库，不能把所有陌生 ID 当成垃圾清掉。

| 结果 | `/repair` 的处理 |
|---|---|
| 远端缺行、版本落后 | 重新排队 |
| 版本相同，空间、维度、向量或删除状态不同 | 增加本地版本后重新排队，让条件更新可以生效 |
| 远端版本更高 | 报告冲突，避免覆盖可能更新的数据 |
| 本地向量无效 | 单独计数，继续检查下一条 |
| 已在投递队列或死信中 | 交由 `/index` 和 `/dead` 管理 |

前三类可修差异都使用同一条带条件的 SQL。只有 ID、版本仍匹配且 `pending=0` 时才提升版本。若对账期间用户撤回，迟到的修复不会改写新状态。对账按页完成，整个扫描期间允许并发写入。重复检查时可能看到新变化。

### Embedding 模型迁移

把五维数组补零到 384 维，无法让它拥有 MiniLM 的语义。即使两个模型维度相同，也不能假定它们共享坐标系。新模型必须重新读取经过权限和证据校验的工具摘要。

1. `/stage` 选取当前用户尚未准备好的记录，每批最多 16 条。在 SQLite 事务外调用模型，以来源 ID、版本和目标空间保存到 `af_embedding_stage`。每条完成后单独保存，进程重启可以续做。
2. 首次准备时固定旧空间，原客户端可以继续查询和更新。若旧库已经混有多个空间，迁移期间保留各自的读取视图，暂停普通分享直到完成切换。用户仍可撤回。新增或修改的来源需要补算，撤回会清理暂存结果。
3. `/activate` 在一个 SQLite 写事务中检查覆盖率和目标访问权，更新用户的活动空间及有效向量。缺一条就回滚。旧客户端不能再按旧模型分享或召回，重新用正确的模型参数启动即可。
4. 切换触发增量投递，`/sync` 后 pgvector 收到新版本。同步前由 SQLite 回退。两个数据库之间仍是最终一致，原子切换边界在 SQLite 内。
5. 切回时使用原模型重新 `/stage` 和 `/activate`。本课没有保留可一键回滚的第二套在线索引。正式选型还应先对比新旧模型的召回率、误召回率、时延和成本。

### 多实例一致性

Go 进程 A 和 B 各有自己的 Mutex。要让它们协调工作，必须把协作状态放在双方都能看到的地方。本机多个进程打开同一 SQLite 文件，利用 [SQLite 写事务的隔离](https://www.sqlite.org/isolation.html)原子领取待办。

```text
A 领取 V7，获得 30 秒租约 L1，提交 SQLite 事务
A 调用 pgvector，发生进程中断
B 在租约未过期时跳过 V7
B 在租约到期后领取 V7，取得新令牌 L2
B 重放 V7，确认 ID + V7 + L2 后清除 pending
A 即使迟到也无法用 L1 清除 B 的状态
```

租约解决谁现在可以投递，版本解决什么内容可以落库，幂等写入处理“远端已成功但本地尚未确认”的崩溃。批次等待远端最多 15 秒，不持有 SQLite 事务。进程正常退出时会尽量提前释放租约。

**适用边界**。本课验证同机多进程。三台 API 主机各持一个 SQLite 文件会有三份独立的真相，无法靠共享向量库自动合并。跨主机部署应使用共同的权威存储，例如由一个记忆服务管理 PostgreSQL 中的证据、分享、版本、发件箱与租约，再让多个 API 实例调用它。避免通过网络共享目录扩展 SQLite，参见 [SQLite 适用场景](https://www.sqlite.org/whentouse.html)。

## 2. 动手实验

沿用 [L4.8 的数据库](index-sync.md)。本课新增表和触发器均位于本机 SQLite，打开 `--pg` 会话时自动创建，无需重建 Docker 卷。以下命令在 `backend/investigator` 中运行，使用新的实验文件。第一次练习先不要启动后台 Worker，以便观察变化。

### 第一步 · 重复分享只索引一次

```powershell
go run ./cmd/l4 --chat kael --db l49.sqlite --pg
```

```text
/new incident demo/shop
查 5xx
/remember
/sync
/remember
/index
/check
/new review demo/shop
/recall 5xx
/quit
```

第二次 `/remember` 后应看到“待同步 0 · 死信 0”。`/check` 显示已检查 1 条，其余差异为 0。

### 第二步 · 先故意提前切换

将 `$py` 指向前一课可以运行本机 MiniLM 的 Python 解释器。已激活该虚拟环境时可以直接取当前 Python 路径。

```powershell
$py = (Get-Command python).Source
go run ./cmd/l4 --chat kael --db l49.sqlite --pg --minilm $py
```

```text
/activate
/stage
/stage
/activate
/sync
/use review
/recall 5xx
/check
/quit
```

第一次切换会被拒绝。两次 `/stage` 在这个例子里分别准备 1 条和 0 条。后续切换成功，仍然引用 `incident` 的 `E001`。

### 第三步 · 切回旧模型并撤回

```powershell
go run ./cmd/l4 --chat kael --db l49.sqlite --pg
```

```text
/use review
/recall 5xx
/stage
/activate
/sync
/recall 5xx
/check
/use incident
/forget
/sync
/check
/quit
```

第一次召回会提示模型不匹配，切回后恢复读取。以下是本机对同一随机 ID 的 PostgreSQL 实测。不同模型的绝对分数不能直接比较质量高低。

| 版本 | 动作 | 存储维度 | 查询 5xx 的相似度 | 来源 |
|---|---|---:|---:|---|
| 1 | 五维词表 | 5 | 0.707 | E001 |
| 2 | MiniLM | 384 | 0.540 | E001 |
| 3 | 切回词表 | 5 | 0.707 | E001 |
| 4 | 撤回 | NULL | 不再召回 | 只留删除标记 |

### 第四步 · 练习排障和多进程接管

`/index`、`/dead`、`/retry`、`/check`、`/repair`、`/sync` 和 `/rebuild` 是整个本地文件的维护命令。`/stage`、`/activate` 只处理当前课堂用户。它们由 CLI 执行，不交给语言模型。

| 现象 | 推荐顺序 |
|---|---|
| 有死信 | `/dead` → 修复故障 → `/retry ID 版本号` → `/sync` |
| 队列空但已确认数据存在差异 | `/check` → `/repair` → `/sync` → `/check` |
| 数据库断连 | 检查容器和实验密码，恢复后等待 Worker 或执行 `/sync` |
| Worker 进程退出 | 使用相同 SQLite 文件重启，等待未释放的租约到期 |

可以在两个终端分别执行 `go run ./cmd/l4 --watch-index l49.sqlite`，观察新分享由其中一个 Worker 确认。两个进程都可用 Ctrl+C 停止。

## 3. 验收与阅读

```powershell
go test -count=1 -v ./internal/adkrun -run 'Test(DeadLetter|DeliveryLease|IndexWorkerCrash|Reconcile|StageThen|MigrationRechecks|MixedLegacy)'
$env:AF_L47_TEST = '1'
$env:AF_L48_PYTHON = $py
go test -count=1 -v ./internal/vectorstore ./cmd/l4 -run 'Test(CompareProjection|IndexMaintenanceCLI)'
Remove-Item Env:AF_L47_TEST,Env:AF_L48_PYTHON -ErrorAction SilentlyContinue
```

[死信和接管测试](../../internal/adkrun/delivery_test.go)用子进程在投递时直接退出，再调整临时库里的租约时间模拟过期。[对账测试](../../internal/adkrun/reconcile_test.go)覆盖对账中撤回，以及整页坏向量之后的正常记录。[迁移测试](../../internal/adkrun/migrate_test.go)覆盖准备中断、并发新增和撤回、旧实例拒写、用户隔离和反向迁移。[CLI 集成测试](maintenance_test.go)在临时 SQLite 文件中制造异常，连接真实本机 pgvector。设置 Python 路径后还会运行真实的双向迁移。
