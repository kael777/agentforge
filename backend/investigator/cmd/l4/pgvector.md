# L4.7 · 把同一份向量交给 Go、Chroma 和 pgvector

先带着一个具体问题读这节课。用户问“历史上有 5 次 5xx 的记录”，数据库能不能区分 0 次、5 次和 21 次？

这次只替换[上节课](retrieval.md)的向量召回。Go 仍负责生成向量、计算 BM25、用 RRF 合并排名、核对计数和评分。全部资料都是模拟故障，不读用户会话，不调用云端模型。`cmd/l4` 的 SQLite 会话和 `/recall` 存储方式保持原样。

## 1. 从以前的 PDF 实验说起

以前的 `rag_app/ingest.py` 把 PDF 按页切块，默认每块 500 个字符，重叠 50 个字符。`text-embedding-3-small` 把每块变成 1,536 维的点。`PersistentClient` 把文本、来源页码和向量放进 `rag_docs`，`query.py` 再传入问题向量，最多拿 5 个片段。你还用 200 和 1,000 字符的分块做过对照。

换到 PostgreSQL 后，可以在同一行保存业务字段、正文和向量。扩展 `vector` 提供数据类型、计算距离的运算符和可选的近似索引。它不负责理解 PDF、切块或选择 Embedding 模型。

| 操作 | 之前的 Chroma 用法 | 本课的 pgvector 用法 |
|---|---|---|
| 持久化 | `PersistentClient(path=...)` 管理本机目录 | PostgreSQL 数据目录挂到独立 Docker 卷 |
| 数据组织 | collection 里有 ID、documents、metadatas、embeddings | 表中有复合主键、作用域、原文和 `vector(5)` |
| 写入 | `collection.add(...)`，更新可用 `upsert` | `INSERT ... ON CONFLICT DO UPDATE`，一批共用事务 |
| 筛选 | `where` 按元数据过滤 | `WHERE` 约束所属用户、目标、服务和语料版本，可与业务表 JOIN |
| 最近邻 | `query(query_embeddings=[v], n_results=k)` | `ORDER BY embedding <=> $1::vector LIMIT $2` |

想快速在 Python 验证一套分块策略，Chroma 的本地客户端很方便。业务数据已经在 PostgreSQL 中，想让证据撤销、权限和向量更新参加同一事务时，pgvector 有优势，也要承担数据库维护成本。AgentForge 目前的会话在 SQLite，不能直接跨库共享事务。

### 先统一距离的含义

旧实验没有显式选择距离函数。[Chroma 的默认 l2](https://docs.trychroma.com/docs/collections/configure) 计算平方欧氏距离，旧的 `1.3` 是结合当时 PDF 和查询样本选出的拒答线。[pgvector](https://github.com/pgvector/pgvector#querying) 中 `<->` 返回欧氏距离，`<=>` 返回余弦距离。把距离交给 Go 前要先统一方向。

```text
余弦相似度 = 点积 / (两个向量的长度之积)       越大越近
余弦距离   = 1 - 余弦相似度                 越小越近
```

例如 `[1,0]` 和 `[2,0]` 方向相同，余弦距离为 0，平方欧氏距离为 1。两边都归一化为单位向量时，平方欧氏距离等于两倍余弦距离。换语料、模型或距离后要重新评估阈值。

本次让 Chroma 和 pgvector 都用余弦距离，输入完全相同的[五维词表向量](../../internal/memory/vector.go)，顺序是 5xx、请求、采样、网关、实例。原有 1,536 维集合不参与本次写入或评分。

## 2. 在 Docker Desktop 启动实验库

以下 PowerShell 命令从仓库根目录开始。首次需要下载镜像和 Go 依赖。先确认 `desktop-linux` 指向本机 Docker Desktop 的命名管道。

```powershell
Set-Location backend/investigator
docker context inspect desktop-linux --format '{{.Endpoints.docker.Host}}'
$file = 'lessons/pgvector/lab.password'
if (-not (Test-Path $file)) { [IO.File]::WriteAllText((Join-Path $PWD $file), [guid]::NewGuid().ToString('N')) }
$compose = 'lessons/pgvector/compose.yaml'
docker --context desktop-linux compose -p agentforge-l47 -f $compose up -d --wait
docker --context desktop-linux compose -p agentforge-l47 -f $compose ps
docker --context desktop-linux compose -p agentforge-l47 -f $compose exec -T db psql -U postgres -d agentforge_l47 -c "SELECT extversion FROM pg_extension WHERE extname='vector';"
```

看到 `healthy` 和 `0.8.2` 就可以继续。服务只发布 `127.0.0.1:55447`。[Compose](../../lessons/pgvector/compose.yaml) 固定镜像摘要，数据放在 `agentforge-l47_data` 卷。[初始化 SQL](../../lessons/pgvector/init.sql) 在新卷首次启动时执行 `CREATE EXTENSION vector`，创建表和实验账号 `af_eval`。Go 用该账号操作表，容器内的管理员通过本地 socket 检查数据。

`lab.password` 是忽略提交的本机随机密码文件。保留该文件以便重启。重新生成文件不会修改旧卷中的数据库密码。端口占用时先检查本机服务，避免停掉其他项目。没有 Docker 时仍可运行 `go run ./cmd/rageval`。

## 3. 读懂 Go 的 VectorStore

从[接口](../../internal/vectorstore/store.go)进入[实现](../../internal/vectorstore/postgres.go)，再看[评测如何调用](../rageval/stores.go)。

```go
type VectorStore interface {
    Upsert(context.Context, Scope, []Record) error
    Search(ctx context.Context, scope Scope, query []float64, k int) ([]Hit, error)
    Delete(ctx context.Context, scope Scope, id string) error
}
```

1. **写入**。`memory.Metrics` 为 20 篇资料中的 12 篇生成了向量。其余 8 篇仍参加 BM25。零向量没有余弦方向，不能用全零填补空向量。Go 检查维度、有限性和转换到 float32 后的范数，再由 `pgvector-go` 格式化参数、`pgx` 执行事务。中途出错整批回滚。
2. **定位快照**。本课固定 `student / demo/shop / api / metrics-v1`，用带向量记录的内容摘要命名 collection。同一批资料重复运行更新同一组行。正文、顺序或向量变化会形成新快照，旧快照留在实验卷。换 Embedding 模型即使维度相同也应换 `Space`，换 1,536 维还需要新列或新表和重建索引。
3. **搜索**。可信宿主传入完整 `Scope`，先限制范围再取最近的 k 条。若别人的记录更近，先从全表取 Top‑1 再过滤会漏掉自己的答案。这里依靠应用查询限制范围，持有数据库账号仍能读整张实验表。接入真实多租户前还要验证身份、共享和撤销、有效期与原始证据，评估数据库行级安全策略。
4. **交给 Go 排序**。`WithDense` 共享原有词法索引，拿到候选后校验文档 ID 与原始位置，按相似度排序，同分按输入位置。候选宽度 12，相似度下限 0.5，最终 K=3。空查询向量跳过向量路，仍能查关键词。真实数据库错误向上传递，不冒充“没有结果”。
5. **删除**。以完整作用域和文档 ID 精确删除，重复删除同一 ID 也能成功。评测再次运行会按夹具重新写入，实验数据不能当作用户的长期记忆。

## 4. 跟踪一次召回

```powershell
go run ./cmd/rageval -pg -query "历史上有 5 次 5xx 的记录"
```

`pg` 的前三名依次是 `api-zero`、`api-high`、`api-five`。三篇都提到了请求和 5xx，向量全是 `[1,1,0,0,0]`。问题向量是 `[1,0,0,0,0]`，相似度都是 `1/√2 ≈ 0.707`。`pg+hybrid` 把 `api-five` 提到第二名。`pg+rerank` 校验“5 次 5xx”后只留下它。

用下面的命令进数据库，手算后再看真实结果。

```powershell
docker --context desktop-linux compose -p agentforge-l47 -f $compose exec db psql -U postgres -d agentforge_l47
```

```sql
SELECT collection, count(*) FROM chunks GROUP BY collection;
SELECT doc_id, embedding, 1 - (embedding <=> '[1,0,0,0,0]') AS similarity
FROM chunks
WHERE owner_id='student' AND target='demo/shop' AND service='api'
  AND space='metrics-v1' AND collection LIKE 'l46-%'
ORDER BY embedding <=> '[1,0,0,0,0]', ordinal, doc_id LIMIT 3;
```

这条观察用 SQL 假设只有一份实验快照。多份时把 `LIKE 'l46-%'` 换成上面查到的完整集合名做等值过滤。Go 代码始终用完整集合名和绑定参数。

### 看看 HNSW 何时生效

在刚才的 psql 中执行下面这组语句。事务回滚后评测表会保持原样。

```sql
BEGIN;
EXPLAIN (COSTS OFF) SELECT doc_id FROM chunks ORDER BY embedding <=> '[0,0,1,0,1]' LIMIT 3;
CREATE INDEX l47_demo ON chunks USING hnsw (embedding vector_cosine_ops);
SET LOCAL enable_seqscan=off;
EXPLAIN (COSTS OFF) SELECT doc_id FROM chunks ORDER BY embedding <=> '[0,0,1,0,1]' LIMIT 3;
ROLLBACK;
\q
```

第一次实测是 `Seq Scan` 加排序。第二次出现 `Index Scan using l47_demo`。这里暂时降低了顺序扫描的优先级，让你观察单一距离排序如何使用索引。实际 Go 查询还包含范围过滤与同分排序。12 条记录很少，默认评测使用精确检索。这个演示不能证明索引更快。

[pgvector 的近似索引](https://github.com/pgvector/pgvector#filtering)可能在扫描候选后才套用过滤条件。满足范围的结果可能不足 K 条。未来扩大规模时，先用同一范围的精确结果测近邻召回率，再比较 `ef_search`、迭代扫描、分区对召回和延迟的影响。

## 5. 用同一组问题比较三个实现

```powershell
go run ./cmd/rageval -pg
go run ./cmd/rageval -pg -challenge
go run ./cmd/rageval -pg -challenge -json
```

可选加入 Chroma。已有旧实验虚拟环境时，直接把 `$py` 指向其中的 `Scripts\python.exe` 即可。没有时可在临时目录单独安装这次用的版本。

```powershell
$venv = Join-Path $env:TEMP 'agentforge-l47-chroma'
python -m venv $venv
$py = Join-Path $venv 'Scripts\python.exe'
& $py -m pip install 'chromadb==1.5.9'
go run ./cmd/rageval -pg -chroma $py
go run ./cmd/rageval -pg -chroma $py -challenge
```

[Python 适配器](../rageval/chroma.py)只创建临时集合，禁用默认 Embedding，显式选择 cosine。Go 通过标准输入输出传递数据。每次启动一个独立进程，不打开旧 `chroma_db`。两端看不到题目标签。Chroma 只接收这份已筛选的模拟语料，不承担 Go 存储接口的权限检查。

### 实测结果

复用 [26 道回归题](../rageval/testdata/cases.json)和 [10 道挑战题](../rageval/testdata/challenge.json)。三种实现同一策略下的有序 Top‑3 ID 在回归集一致 26/26，挑战集一致 10/10，包含共同留空。下面每行是三者共同的结果。

| 题集 | 策略 | Recall@3 | MRR@3 | 首位命中 | 无答案正确留空 |
|---|---|---:|---:|---:|---:|
| 回归 | 纯向量 | 0.550 | 0.408 | 0.300 | 4/6 |
| 回归 | BM25 + 向量 + RRF | 1.000 | 0.950 | 0.900 | 1/6 |
| 回归 | 混合后重排 | 1.000 | 1.000 | 1.000 | 6/6 |
| 挑战 | 纯向量 | 0.571 | 0.310 | 0.143 | 1/3 |
| 挑战 | BM25 + 向量 + RRF | 0.857 | 0.714 | 0.571 | 0/3 |
| 挑战 | 混合后重排 | 0.857 | 0.786 | 0.714 | 1/3 |

**同序和答对是两件事。** 例如“worker 的 DNS 请求临时失败”中，词表只识别了“请求”，目标资料 `dns` 没有向量。三套混合重排都把 `api-zero` 放到了第一。挑战集单用 BM25 的 Recall@3 达到 1.000，但三道无答案题全有误召回。下一步可以单独检查“请求”这种泛词如何淹没错误码和领域实体。

**为什么还要比每题的 ID？** 第一次跑时，Go 在“哪个实例缺失采样”和“入口限流时网关的请求量”两题上与数据库的混合排名不同，汇总指标却一致。两个长度为 `√2`、点积为 1 的向量理论余弦恰好是 0.5。Go 算得 `0.49999999999999989`，数据库返回 0.5。现在[阈值判断](../../internal/memory/search.go)允许 `1e-12` 的舍入误差，排序仍用原分。对应的[边界测试](../../internal/memory/search_test.go)同时覆盖略低于阈值的负例。

**适用范围**。12 条向量刚好装得下整个候选池。此处验证接线、过滤、排序与相关性回归，不能外推到大规模 ANN 召回率、吞吐量或生成答案的事实准确性。数据库模式用逐题同序数替代耗时列，避免混合 Python 管道、本机 Docker 网络和内存调用成本。指标定义见[评测说明](../rageval/README.md)。

## 6. 验收、重启和停止

```powershell
go test -count=1 ./...
$env:AF_L47_TEST='1'
# 已准备 Chroma 时再设置这一项
if ($py) { $env:AF_L47_CHROMA=$py }
go test -count=1 -v ./internal/vectorstore ./cmd/rageval ./internal/memory
Remove-Item Env:AF_L47_TEST
Remove-Item Env:AF_L47_CHROMA -ErrorAction SilentlyContinue
```

检查 `TestPostgres` 和 `TestStoreEvaluation/pg` 都是 `PASS`。前者覆盖作用域隔离、同分顺序、重复写入、整批回滚、重新连接、删除和取消。后者逐题对照三个检索策略。启用 Python 时还会运行 `TestStoreEvaluation/chroma`。

验证持久化要在重启后直接查询。重新运行 `rageval` 会先补写文档，掩盖数据丢失。

```powershell
$check = "SELECT count(*), md5(string_agg(row_to_json(chunks)::text,',' ORDER BY collection, ordinal, doc_id)) FROM chunks"
docker --context desktop-linux compose -p agentforge-l47 -f $compose exec -T db psql -U postgres -d agentforge_l47 -c $check
docker --context desktop-linux compose -p agentforge-l47 -f $compose restart db
docker --context desktop-linux compose -p agentforge-l47 -f $compose up -d --wait
docker --context desktop-linux compose -p agentforge-l47 -f $compose exec -T db psql -U postgres -d agentforge_l47 -c $check
```

首次实验的两次查询都应有 12 行资料且内容校验值相同。学完想释放端口时执行 `docker --context desktop-linux compose -p agentforge-l47 -f $compose stop`，下次执行 `up -d --wait` 即可继续。
