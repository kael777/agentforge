# L4.8 · 用真实 Embedding 同步 SQLite 与 pgvector

后续的 [L4.9](index-maintenance.md) 补充了死信隔离、差异修复和分批迁移。显式执行 `/activate` 后，旧模型客户端需要换到已激活的空间。

假设 `incident` 昨天查到了 5 次 5xx，用户今天用 `review` 回顾故障。分享之后 PostgreSQL 断线，`review` 还能找到记录吗？如果用户在断线期间撤回了分享，旧索引还能把它带回来吗？

本课的答案是**新分享可以从 SQLite 查到，已撤回的分享要从候选中消失**。可以容忍索引更新有延迟，读取权限和证据有效性要以 SQLite 的最新核验为准。下面先理解设计，再亲自跑一遍。

## 1. 真实 Embedding 在做什么

[L4.7](pgvector.md) 的五维词表里有一根“网关”轴。神经网络学出来的 384 个坐标不能这样逐个命名。我们用以前 Chroma 实验缓存的 [all-MiniLM-L6-v2](https://huggingface.co/sentence-transformers/all-MiniLM-L6-v2)，尝试把含义相近的句子映射到方向相近的向量。

```text
文本 → tokenizer 分词 → token ID 与注意力掩码
     → Transformer 根据上下文生成每个 token 的向量
     → 对有效 token 求均值 → 按 L2 长度归一化 → 384 个数
```

[Go 适配器](../../internal/memory/minilm.go)实现与 `Metrics`、`OpenAI` 相同的 `Embedder` 接口。模型输入走标准输入，15 秒超时。小型 [Python 辅助程序](../../internal/memory/minilm.py)只做本机 ONNX 推理，每次启动一个进程，便于看清调用边界。同步、权限、事务和排序都在 Go。模型和 tokenizer 文件的指纹、池化方案版本及维度共同标识向量空间。使用期间请保持这两个文件不变。

本机的两次相似度实测如下。它验证了模型在工作，不能代表运维中文语料的整体质量。

| 原句 | 对照句 | 余弦相似度 |
|---|---|---:|
| API gateway timeout | The gateway timed out | 0.754 |
| API gateway timeout | Summer apples are sweet | 0.040 |

同一问次的同一工具只保留一份已分享记录。切换模型时，已存在的其他空间不会混入候选。切回原任务，对最新一问再次执行 `/remember` 会用当前模型重新编码并更新这份分享。`/rebuild` 只重投 SQLite 已存的向量，无法把旧向量转换成新模型的向量。批量迁移需要从已授权的原始观测重新生成，并在迁移过程中检查版本。

## 2. 两个数据库怎样配合

如果按顺序执行两条独立写入，第一条提交后进程崩溃，第二条就丢了。即使换个顺序，仍然存在中间状态。这里用[事务发件箱](https://microservices.io/patterns/data/transactional-outbox.html)保存还需要投递的工作。每个来源只保留最新版本，允许跳过已被覆盖的中间状态。

```text
/remember → 从工具结果取可信观测 → 计算 Embedding
          → SQLite 的一次事务
               ├─ af_memories        更新分享和向量
               └─ af_vector_state    同步版本 +1，pending = 1
                      ↓ COMMIT
/sync 或 --watch-index 读取这一批，释放 SQLite 连接
                      ↓
             PostgreSQL 条件写入 af_memory_index
                      ↓ 成功
             SQLite 仅确认同一个 ID、同一个版本
```

### 三个不同的问题，三个不同的版本

| 名称 | 防止什么问题 | 例子 |
|---|---|---|
| `Space` | 不同模型坐标混用 | 两个同为 384 维的模型也可能不可比较 |
| `epoch` | 耗时的旧分享覆盖撤回 | 开始推理时读到 0，推理期间用户撤回使它变成 1，旧写入失败 |
| `version` | 同步消息乱序、重复和旧确认 | 第 1 版写入晚于第 2 版删除到达，PostgreSQL 拒绝第 1 版 |

[SQLite 写入](../../internal/adkrun/memory_sqlite.go)在计算 Embedding 前记住问次和撤回计数，进入事务后重新匹配。推理失败时，本次分享不会提交，原始问答仍在。即使当前没有任何分享，`/forget` 也会增加撤回计数。

[发件箱](../../internal/adkrun/projection.go)使用 [SQLite 触发器](https://www.sqlite.org/lang_createtrigger.html)覆盖插入、内容变化、撤回及外键级联删除。首次启用索引时补录旧分享。触发器持久保存在该 SQLite 文件里，之后不带 `--pg` 的进程写入同一个文件也会留下待办。同步命令作用于整个文件，属于本机维护操作，不能当作远端用户或模型可调用的工具。

[pgvector 接收端](../../internal/vectorstore/projection.go)使用 [ON CONFLICT 带条件更新](https://www.postgresql.org/docs/current/sql-insert.html)。同版本同内容可以安全重放。删除后留下随机 ID 和版本号，清空向量及空间。这个删除标记叫 tombstone。直接删除整行会丢掉版本，迟到的第 1 版就可能再次插入。

举个崩溃恢复的例子。写完 PostgreSQL 后来不及确认 SQLite，下一轮会再投一次。若此时 SQLite 已从第 1 版走到第 2 版，第 1 版的确认执行下面的语句只会影响零行。第 2 版仍在队列里。

```sql
UPDATE af_vector_state SET pending=0
WHERE id=? AND version=? AND pending=1;
```

这里实现的是至少一次投递、幂等写入和最终一致。只有手动同步或运行同步进程、数据库恢复可用、待办能正常处理时，两边才会收敛。

## 3. 读的时候怎么防止旧数据泄露

1. SQLite 根据当前用户、其他任务、相同目标与服务、资源版本、实例成员、网关成员、观察窗口、30 天保留期及模型空间筛选。再从 `af_turns` 的工具事件重建事实，核对证据 ID。
2. 只将允许的随机 ID 和版本组成列表交给 pgvector。SQL 用 `unnest` 把列表当作表，再按 ID 和版本连接，限制模型空间和维度，最后按距离排序。PostgreSQL 保存向量及索引元数据，不保存聊天原文。向量仍应按敏感数据保护。
3. 任一候选缺失、版本落后、连接失败或单次查询超过两秒，使用同一份 SQLite 快照在 Go 中重算全部候选。BM25、RRF 和重排继续复用 L4.6。空查询向量仍可走 BM25。父请求被取消时直接停止。
4. 考虑到 Embedding 和检索可能很慢，返回前重新读 SQLite。如果另一进程在检索中撤回，已失效的候选会被剔除。撤回不会抹除历史问答，也无法追回已经交付的内容。

## 4. 在本机动手

在 `backend/investigator` 目录运行。先按 [L4.7 的 Docker 步骤](pgvector.md)生成本地密码并启动实验库。新卷会自动初始化。已有 L4.7 数据卷请执行一次下面的幂等迁移。本次开发机已执行，无需删除旧卷。

```powershell
Get-Content -Raw -Encoding UTF8 lessons/pgvector/memory.sql |
  docker --context desktop-linux compose -p agentforge-l47 -f lessons/pgvector/compose.yaml exec -T db psql -U postgres -d agentforge_l47 -v ON_ERROR_STOP=1
```

[新表](../../lessons/pgvector/memory.sql)单独使用 `vector`，让不同空间存放不同维度的向量。L4.7 的五维 `chunks` 表保持原样。

先挑一个新的 SQLite 文件。只练同步时可以用五维词表。

```powershell
go run ./cmd/l4 --chat kael --db l48-metrics.sqlite --pg
```

用真实模型时，选已安装 `numpy`、`tokenizers`、`onnxruntime` 的 Python。模型缓存目录需要含 `model.onnx` 和 `tokenizer.json`。程序不下载模型、不打开旧 Chroma 集合、不调用云端 API。以下路径适用于已激活的实验虚拟环境。

```powershell
$py = (Get-Command python).Source
& $py -I -c "import numpy, tokenizers, onnxruntime"
Get-ChildItem "$HOME/.cache/chroma/onnx_models/all-MiniLM-L6-v2/onnx"
go run ./cmd/l4 --chat kael --db l48.sqlite --pg --minilm $py
```

### 第一轮 · 先看延迟，再手动同步

```text
/new incident demo/shop
查 5xx
/remember
/index
/new review demo/shop
/recall 5xx
/sync
/recall 5xx
```

在这台机器上用 MiniLM 跑出的结果节选如下。前后引用同一条工具证据。

```text
待同步 1
向量来源 SQLite   · 向量相似度 0.540 · 来源 incident · 第 1 问 · http_overview · E001
本次确认 1 · 待同步 0
向量来源 pgvector · 向量相似度 0.540 · 来源 incident · 第 1 问 · http_overview · E001
```

### 第二轮 · 先撤回，故意晚一点同步

```text
/use incident
/forget
/use review
/recall 5xx
/index
/sync
```

`/recall` 应当立即显示“未找到相关历史观测”。此时 `/index` 仍有一条删除待办。`/sync` 后 PostgreSQL 中对应行的向量才会变为 NULL。

### 第三轮 · 重建索引和自动补投

```text
/use incident
/remember
/sync
/rebuild
/index
/sync
/quit
```

每次 `/sync` 最多投递 64 条。`/index` 统计本机未确认的版本，零待办无法证明远端索引从未丢失。需要修复时用 `/rebuild` 重新排队，包含删除标记。不能通过清空 SQLite 来重建。

要让同步自动进行，另开终端，进入相同目录，指定同一份已存在的 SQLite 文件。

```powershell
go run ./cmd/l4 --watch-index l48.sqlite
```

[同步进程](index_worker.go)启动后先同步一批，正常每 2 秒检查，失败后按 2、4、8 秒退避，最长 1 分钟。Ctrl+C 停止，重启后继续处理未确认项。它不需要模型或用户密钥。

## 5. 验收与适用边界

```powershell
go test -count=1 ./...
$env:AF_L47_TEST='1'
$env:AF_L48_PYTHON=$py
go test -count=1 -v ./internal/memory ./internal/vectorstore ./internal/adkrun ./cmd/l4
Remove-Item Env:AF_L47_TEST,Env:AF_L48_PYTHON -ErrorAction SilentlyContinue
```

| 测试 | 故障或行为 |
|---|---|
| [SQLite 与同步](../../internal/adkrun/projection_test.go) | 触发器失败整笔回滚、确认丢失、重启重放、并发撤回、旧确认、模型切换、过期清理 |
| [PostgreSQL](../../internal/vectorstore/projection_test.go) | 乱序写入和删除、重复投递、维度与授权列表、缺行时回退 |
| [本机模型](../../internal/memory/minilm_test.go) | 384 维向量、相关句与无关句、取消 |
| [CLI 和同步进程](projection_test.go) | 整条命令链、旧库补录、退避与恢复 |

适用范围是同一台机器、同一个 SQLite 文件和独立实验库。当前做法会先读取全部符合范围的向量，再让 PostgreSQL 做精确搜索，适用于学习一致性和小规模实验。生产化还需考虑分页、持久失败的隔离与告警、删除标记的安全回收、数据库备份恢复后的版本冲突，以及中文检索阈值的单独评测。不要把同一份 SQLite 备份复制到多个独立写入端后共用索引。
