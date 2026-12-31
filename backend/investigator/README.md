# Step 9 · 运维 CLI 与只读排障 Agent

[学习计划](../../docs/superpowers/plans/2026-12-25-step-09-agent-engineering-learning.md) · [Step 9 实施计划](../../docs/superpowers/plans/2026-12-26-af-cli-and-agent.md) · [多网关架构](../../docs/agentforge-cli.md)

`cmd/af` 串联资源清单、检查器、策略和审计。`cmd/l0` 使用假模型，`cmd/l1` 通过 OpenAI Go SDK 练习 DeepSeek 的请求协议，`cmd/l2` 运行一次本地工具往返，`cmd/l3` 根据观测决定是否继续调查。默认都不需要密钥、数据库、Docker 或远端服务器。

## L5 · Planning、Reflection 与复杂任务编排

在 `backend/investigator` 运行 `go run ./cmd/l5 --case counter demo/shop`。看到三条数据库超时事件后，先猜连接池等待是否会上升，再看 E005 如何改变结论。用 `--case logs-down --strategy staged` 观察什么时候可以少查一项。详见 [L5 教程与八组离线样本](cmd/l5/README.md)。

**[L5.1 · 多 Agent 协作与 Supervisor](cmd/l5/supervisor.md)**　运行 `go run ./cmd/l5 --supervisor --case counter demo/shop`，对照同一份调查在单 Agent 和多 Agent 下的证据与结论。用真实 ADK Go 自定义 Agent、独立的内存会话和离线规则，练习任务委派与结果核验。

**[L5.2 · 多模型路由与调用链](cmd/l5/routing.md)**　运行 `go run ./cmd/l5 --routing auto demo/shop`，再把 `auto` 换成 `cycle`。检查为什么第二次调查有 5 条规划记录，却只调用模型 3 次。

### Agent 工程实战八课

| 课次 | 主题 |
|---|---|
| 1（L5.2） | 多模型路由、Agent 调用链与循环检测 |
| 2 | [MCP 工具发现与 A2A 任务委派](cmd/protocols/README.md) |
| 3（L6） | [结构化输出、Guardrails 与事实校验](cmd/l6/README.md) |
| 4（L7） | [Agent 权限、提示注入与人工审批](cmd/l7/README.md) |
| 5（L8） | [Agent 可观测性、OpenTelemetry 与 Token 成本](cmd/l8/README.md) |
| 6（L9） | [Agent 自动化评测、事实准确率与 LLM-as-a-Judge](cmd/l9/README.md) |
| 7（L10） | [Eino、Google ADK、LangGraph 对照实战](cmd/l10/README.md) |
| 8（L11） | [毕业项目 · 自主排障与 DeepSeek、OpenAI 配对评测](cmd/l11/README.md) |

第二课动手入口为 `go run ./cmd/protocols demo --case counter demo/shop`。命令在本机启动 MCP 标准输入输出子进程和 A2A 回环服务，拿到报告后自动退出。

第三课运行 `go run ./cmd/l6 --case pool --proposal rising demo/shop`，再将 `pool` 换成 `counter`。同一份 JSON 引用同一个 E005，为什么一次通过、一次只留下证据？用 `go run ./cmd/l6 demo/shop` 查看包含反证的合格报告。

第四课运行 `go run ./cmd/l7 --case drift`，核对目标后按提示批准一次本地模拟。观察为什么批准仍有效，程序却因剩余就绪副本从 2 降至 1 而拒绝。换成 `--case ok` 作对照，或用 `--case injection` 看伪造批准如何在读清单前被拦截。没有实际重启能力。

第五课运行 `go run ./cmd/l8 --case counter`，沿着 C003 和 C004 找到两个并行专家，手算 4 次模型请求的模拟费用。用 `--case retry` 看超时重试如何计费，用 `--case unknown` 看为什么成功的调查也可能只拿到费用小计。详见[调用树、审批复检与离线回放](cmd/l8/README.md)。

第六课运行 `go run ./cmd/l9`，用 16 个合成样本对照宿主直接调用和 ADK 专家委派。再运行 `go run ./cmd/l9 --case counter --demo omit --judge demo`，观察为什么事实准确率 100%、模拟裁判给满分，任务仍然失败。详见[设计评测集、核对证据与校准裁判](cmd/l9/README.md)。

第七课先用 `uv sync --project cmd/l10 --locked --python 3.13` 准备 LangGraph 环境，再运行 `go run ./cmd/l10 --case counter`。对照 Eino 的图局部状态、Google ADK 的会话事件和 Python 状态图如何完成同一项排障任务。单独运行 `--runtime eino` 或 `--runtime adk` 不需要 Python。详见[逐步实现与实测记录](cmd/l10/README.md)。

第八课运行 `go run ./cmd/l11 --case counter` 逐轮看模型如何申请调查、宿主如何验证证据，再运行 `go run ./cmd/l11` 复用第六课的评测集。默认只用本机 HTTP 模拟，云端实验需显式开启并确认请求上限。详见[模型接入、对照原理与实测边界](cmd/l11/README.md)。

## 第二阶段 · L4 Google ADK Go

在 `backend/investigator` 中运行 `go run ./cmd/l4 demo/shop`。观察三条事件分别来自谁，再看 [L4 教程](cmd/l4/README.md) 里的幂等性案例和手写循环对照表。ADK 使用本地模拟模型与内存会话，复用只读工具、预算和证据账本。

只改 [L4 练习](internal/adkrun/practice_test.go) 中带编号的四个 `nil`。运行 `go test -count=1 -v ./internal/adkrun -run '^TestADKPractice$' -practice` 逐项验收。

**[L4.1 多轮对话与任务隔离](cmd/l4/sessions.md)**　运行 `go run ./cmd/l4 --sessions`，观察两位用户交错提问。再用 `go run ./cmd/l4 --chat kael` 自己创建、切换任务并追问。会话只保留在当前进程中。

**[L4.2 持久化、恢复与跨进程并发](cmd/l4/persistence.md)**　运行 `go run ./cmd/l4 --chat kael --db l4.sqlite`。第一次用 `/new api demo/shop` 创建任务，问「查采样覆盖」。退出重开后用 `/use api` 恢复，再问「现在呢？」。练习仅使用本地 SQLite 和离线模型。

**[L4.3 任务上下文与消息构建](cmd/l4/context.md)**　让第一轮对话滑出四轮窗口，检查第六问能否找回原始目标。再对比「上次查到什么？」和「现在呢？」的工具调用记录。

**[L4.4 Token 预算、增量摘要与证据校验](cmd/l4/summary.md)**　用 `/summary` 观察第一问的事实和第二问的假设如何进入摘要。重启后检查来源和进度，再用测试模拟一次中断。

**[L4.5 长期记忆与 RAG](cmd/l4/memory.md)**　用 `/remember` 选取工具观测，到同一用户的另一个商城任务里用 `/recall 服务端报错` 查找。手算向量相似度，比较历史引用和本轮实时取数。

**[L4.6 混合检索、HNSW 和重排](cmd/l4/retrieval.md)**　运行 `go run ./cmd/rageval` 和 `go run ./cmd/rageval -challenge` 对照六种方法。用 `go run ./cmd/rageval -graph` 独立验证近邻召回与耗时，详见[评测报告](cmd/rageval/README.md)。

**[L4.7 从 Chroma 到 pgvector](cmd/l4/pgvector.md)**　启动独立的本机 PostgreSQL 实验库，阅读 Go `VectorStore`，用 `go run ./cmd/rageval -pg` 检查向量召回、混合和重排的逐题排名。可选加入临时 Chroma 集合。

**[L4.8 真实 Embedding 和记忆同步](cmd/l4/index-sync.md)**　从 `go run ./cmd/l4 --chat kael --db l48.sqlite --pg` 开始，用 `/index`、`/sync`、`/rebuild` 观察 SQLite 发件箱与 pgvector 的版本变化。可选本机 MiniLM 和独立同步进程。

**[L4.9 记忆索引维护与模型迁移](cmd/l4/index-maintenance.md)**　验证多进程租约、坏记录隔离、增量对账修复。用 `/stage` 和 `/activate` 演练 5 维词表与 384 维 MiniLM 之间的双向迁移。

## 第二阶段 · L3 Agent Loop

在 `backend/investigator` 下运行。比较两个窗口的第二轮回复，观察本机模拟模型何时继续查采样覆盖，何时直接结束。

```powershell
go run ./cmd/l3 --window 5m demo/shop
go run ./cmd/l3 --window 15m demo/shop
```

按 [L3 教程](cmd/l3/README.md) 分三步写 [yourLoop](internal/investigation/practice_test.go)。默认最多请求模型 6 次，最后一次禁用工具。离线样本和模拟模型仅用于验证控制流。

继续运行 `go test -count=1 -v ./internal/investigation -run '^TestBudgetWalkthrough$'`，观察[预算预扣、超时重试和重复查询](cmd/l3/README.md#第五步跟踪一次超时重试和重复查询)。实验显式开启一次重试，使用虚拟时钟，不调用云端模型。

## 第二阶段 · L2 Tool Calling

在 `backend/investigator` 下执行。先看本地 CLI 给出的 HTTP 计数，再观察同一组数据如何经过一个 Go 工具，出现在第二轮请求里。

```powershell
go run ./cmd/af metrics --window 15m --json demo/shop
go run ./cmd/l2 demo/shop
go run ./cmd/l2 --tool scrape_status demo/shop
```

按照 [L2 教程](cmd/l2/README.md) 对比两次请求，找出 `c1` 与 `E001` 分别由谁生成，再完成 [Execute 练习](cmd/l2/practice_test.go)。L2 固定使用本机模拟模型与离线样本，不提供云端开关。

## 第二阶段 · L1 用 OpenAI Go SDK 接入 DeepSeek

从 `backend/investigator` 运行。首次构建 L1 可能需要下载 Go 依赖。两条命令都只访问本机的 HTTP 测试服务，真实的 SDK 负责发送请求，预设 JSON 模拟模型回复。

```powershell
go run ./cmd/l1
go run ./cmd/l1 --tools
```

先对比 `stop` 与 `tool_calls`，再跟着 [L1 逐步教程](cmd/l1/README.md) 填写 [yourParams](cmd/l1/practice_test.go) 的三个字段。只有明确加上 `--live` 才会向 DeepSeek 发送可能计费的合成请求。L1 到模型回复为止，不执行工具。

## 第一阶段 · 用 af 独立完成一次摘流预演

**先观察一个现象。** 商城有三个 API 实例，容量下限是两个。如果已经有一个未就绪，还能摘掉另一个吗？下面用同一批合成观测执行六个命令。从仓库根目录打开 PowerShell。

```powershell
cd backend/investigator
go build -o ../../dist/af.exe ./cmd/af
$af = "../../dist/af.exe"
& $af --help
& $af inventory demo/shop
& $af status demo/shop
& $af check --service api demo/shop
& $af drain --dry-run --service api --instance api-01 demo/shop
& $af drain --dry-run --service api --instance api-02 demo/shop
```

也可以用 `go run ./cmd/af status demo/shop` 快速体验。需要检查退出码时请用编译后的程序。Linux 和 macOS 可在模块目录运行 `go build -o ../../dist/af ./cmd/af`。

| 命令 | 看什么 |
|---|---|
| `inventory demo/shop` | 期望部署，含两个网关、站点路由、服务、主机、端点和容量下限 |
| `status demo/shop` | 已取得完整观测，`status=completed`。API 只有 2/3 就绪，`data.health=degraded` |
| `check --service api demo/shop` | 用固定时钟并发检查内嵌样本，`api-02` 为 `not_ready`。不会访问清单中的地址 |
| `drain --dry-run --service api --instance api-01 demo/shop` | 摘除就绪实例后只剩 1 个，结论为 `deny / below_min_ready` |
| `drain --dry-run --service api --instance api-02 demo/shop` | 容量仍有 2 个，下一条规则要求 `require_approval`。没有发起审批或实际摘流 |
| `audit demo/shop` 和 `replay --id ID demo/shop` | 先列出当前应用最近 20 次保存的预演，再用指定记录的输入重算 |

`status` 和 `check` 支持 `--service`，可再加 `--instance` 缩小范围。单实例结果只说明该实例的状态。`drain` 则需要同服务所有实例来计算容量。目标只接受 `demo/shop` 和 `demo/blog`，选项放在目标前。试着对照 `inventory demo/blog`，它也有名为 `api-01` 的实例，端口和网关集合均不同。

**保存与回放。** 默认所有命令只读。仅在预演时主动加 `--record` 才追加一条本地 JSONL，PowerShell 可直接取出记录 ID。

```powershell
$run = & $af drain --dry-run --service api --instance api-01 --record --json demo/shop | ConvertFrom-Json
$run.data.report.final
& $af audit demo/shop
& $af replay --id $run.data.id demo/shop
& $af audit demo/blog
```

`match=true` 表示用当时的输入、时间和规则重算，可以复现报告。回放不读取现在的站点样本，也不会追加记录。CLI 固定使用教学身份 `student`，按身份、环境、应用隔离查询。历史位于 `os.UserCacheDir()/agentforge/af/demo-v1/events.jsonl`。这是本机明文缓存，只支持单个写入进程，可能被清理，不能作为防篡改证据。CLI 使用规划中的第 7 版示例清单，与下方第九课的独立实验分开保存。第九课中未就绪的是 `api-03`。

**给脚本和未来的 Agent。** 加 `--json` 时标准输出只含一个 JSON 对象。`schema_version=1`，`source` 为 `fixture` 或 `audit`。清单和历史查询没有新的采样时间，`observed_at` 为 `null`。错误用 `error.code` 判断。命令是否成功、服务是否健康、策略是否放行是三个独立问题。

| 退出码 | 含义 |
|---|---|
| 0 | 完整结果。继续检查 `data.health`、`data.report.final.decision` 或 `data.match` |
| 1 | 目标或选择范围不可用、审计失败、回放不一致等 |
| 2 | 参数错误，例如遗漏 `--dry-run`、重复选项或单独指定实例 |
| 3 | `partial`，保留已有证据和缺测信息。缺测时预演会拒绝摘流 |
| 130 | 请求被取消 |

**读代码的顺序。** 先从 [main](cmd/af/main.go) 找到依赖装配，再看 [Run](internal/cli/run.go) 如何分流。沿 [Site.Status](internal/source/status.go) 追到检查和聚合，最后看 [preview](internal/cli/preview.go) 为什么要检查同一服务的全部实例。[CLI 测试](internal/cli/run_test.go) 用相同入口验证输出、退出码和磁盘副作用。

```powershell
go test -count=1 -v ./internal/cli
go test -count=1 ./...
```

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

先跟着 [L0.5a 练习卡](../../docs/superpowers/plans/2026-12-26-af-cli-and-agent.md#l05a) 把 `demo/shop` 拆成环境 `demo` 和应用 `shop`。然后读[资源清单开发日志](../../docs/logs/step-09-tdd-inventory.md)，区分部署配置与一次检查读到的样本。

### 检查器第一课 · 接口和依赖注入

在 `backend/investigator` 下运行。所有时间和样本都由程序预设，不会发出网络请求。

```powershell
go run ./lessons/readiness
go test -count=1 -v ./lessons/readiness ./internal/ops ./internal/source -run '^Test(Welcome|CheckReadinessAt|FakeChecker)'
```

1. 打开[课程示例](lessons/readiness/main.go)，先读 `Welcome(g Greeter)`。传入 `Chinese{}` 时返回「你好」，传入 `English{}` 时返回「Hello」。新增的 `Japanese{}` 只需实现 `Hello() string`，沿用同一个 `Welcome` 就能返回「こんにちは」。接口约定方法签名，谁来执行由传参的人决定。
2. 对照 [ReadinessChecker](internal/ops/checker.go)。`CheckReadinessAt` 接收一个检查器，用传入的 `ctx` 调用一次 `Check`，再用 `AsOf` 判断样本是否仍有效。它不导入具体数据源包。没有配置探针时传入 `nil`，请求已取消时跳过检查。
3. 打开 [FakeChecker](internal/source/fake_checker.go)。`Result` 存放预设样本，`Err` 模拟读取错误。`var _ ops.ReadinessChecker = FakeChecker{}` 让编译器检查方法签名。它不会执行任何探测。
4. 回到 `main.go`，比较 `show("正常", ready, now)` 和 `show("旧样本", ready, ...)`。同一个样本在第 5 秒有效，第 31 秒过期。把最后一次调用中的 `31` 改为 `30` 后重跑，观察边界。有效期由调用方设置，检查器仍返回最初那一份样本。

| 场景 | 状态 | 原因 | Go 错误 |
|---|---|---|---|
| 正常 | `ready` | 空 | `nil` |
| 队列断开 | `not_ready` | `queue_disconnected` | `nil` |
| 正在摘流 | `not_ready` | `draining` | `nil` |
| 检查超时 | `unknown` | `probe_timeout` | `context.DeadlineExceeded` |
| 旧样本 | `unknown` | `observation_expired` | `nil` |

示例只在本地打印预设错误。真实工具应只向模型提供可展示的原因码。

### 检查器第二课 · context、超时与 httptest

第一课直接预设检查结果。第二课让[临时服务器](lessons/httpchecker/main.go)返回 HTTP 响应，让 [HTTPChecker](internal/source/http_checker.go) 自己判断。全部地址由 `httptest.NewServer` 在本机生成，不需要启动项目后端。

在 `backend/investigator` 目录运行。

```powershell
go run ./lessons/httpchecker
go test -count=1 -v ./internal/source -run '^TestHTTPChecker'
```

**第一步，理解取消信号。** 调用方用 `ctx` 告诉检查器这次工作何时应当停止。`ctx.Done()` 是一个通道，取消或到达截止时间后会关闭。`ctx.Err()` 能区分 `context.Canceled` 和 `context.DeadlineExceeded`。收到信号的代码需要主动返回或调用能处理该信号的库。普通的 `time.Sleep` 会继续睡到原定时间。

**第二步，区分三种时间。**

| 时间 | 示例 | 作用 |
|---|---|---|
| 父任务剩余时间 | 1 秒 | 限制整次调查，包括它发出的请求 |
| `HTTPChecker.Timeout` | 250 毫秒 | 限制单次 HTTP 请求，包含读取正文的等待时间 |
| `maxAge` | 30 秒 | 判断拿到的观测是否仍能使用 |

父任务剩 1 秒、探针限时 250 毫秒时，这次请求最多等待约 250 毫秒。如果父任务只剩 50 毫秒，探针也得跟着停止。`maxAge` 不会延长任何请求。

**第三步，追踪实际请求。** 从 `HTTPChecker.Check` 往下读。

1. `context.WithTimeout(ctx, c.Timeout)` 从父任务派生一个带截止时间的子任务。`defer cancel()` 保证提前成功或失败时也能释放计时器等资源。
2. `http.NewRequestWithContext` 把子任务绑定到 GET 请求。只创建子任务而不传给请求，HTTP 客户端就收不到这个取消信号。
3. `readinessClient.Do` 发出请求。收到 HTTP 503 时调用仍可能成功。检查器随后读取正文、解释结果，并用 `defer resp.Body.Close()` 关闭响应体。客户端拒绝重定向，正文上限为 4 KiB。
4. [实时检查入口](internal/ops/checker.go)把 `time.Now` 作为函数传入，拿到样本后再调用它。若提前执行 `time.Now()`，刚采到的数据可能比判断时间更新，导致 `future_observation`。第一课的 `CheckReadinessAt` 仍用于固定时刻的回放。

**第四步，按项目约定判断就绪。** [API](../api/internal/modules/health/handler.go) 和 [WS](../ws/internal/realtime/server.go) 在管理端口提供 `/readyz`。宿主负责绑定可信的目标地址，这节课只传入临时服务器的地址。

| 收到的证据 | 状态 | 检查错误 |
|---|---|---|
| HTTP 200，JSON 中 `status` 为 `ok` | `ready` | 无 |
| HTTP 503，`status` 为 `error` 或 `shutting_down` | `not_ready` | 无 |
| 非预期状态码、HTML、无效或超限响应 | `unknown` | `probe_failed` |
| 超时或主动取消 | `unknown` | `probe_timeout` 或 `probe_canceled` |

**第五步，看服务端如何验证取消。** 在[测试](internal/source/http_checker_test.go)的 `TestHTTPCheckerDeadlines` 中，临时服务器故意不返回完整结果，改为等 `r.Context().Done()`。客户端超时后终止请求，服务端检测到连接中断才结束等待。服务端的 `r.Context()` 是独立的上下文，客户端的 Go 对象不会通过网络直接传到服务端。`slow_body` 用例先发 200 响应头，专门验证读取正文也会被取消。

### 检查器第三课 · 用固定数量的 Goroutine 并发检查

目标是检查同一服务的多个副本，又不在同一时刻发出全部请求。先从一个只传实例名的例子开始。

#### 1. Goroutine、Channel 和 WaitGroup

```go
package main

import (
    "fmt"
    "sync"
)

func main() {
    jobs := make(chan string)
    var wg sync.WaitGroup

    wg.Add(1)
    go func() {
        defer wg.Done()
        for id := range jobs {
            fmt.Println("检查", id)
        }
    }()

    jobs <- "api-01"
    jobs <- "api-02"
    close(jobs)
    wg.Wait()
}
```

沿着下面的顺序读一遍。

1. **Goroutine 负责执行。** `go func() { ... }()` 把一次函数调用交给 Go 运行时调度。调用方继续往下走。多个检查可以在等待网络响应时交替推进，即使只有一个 CPU 核心也可以并发。
2. **Channel 负责交接。** `make(chan string)` 创建无缓冲通道。发送方执行 `jobs <- "api-01"`，直到有接收方取走这个名字才能继续。发送完成表示任务已经交接，检查本身可能还在执行。`make(chan string, 10)` 允许多缓存 10 个待取的名字，缓存大小与正在运行的检查数是两个参数。
3. **WaitGroup 负责等待。** `Add(1)` 在启动前登记一个工作协程。`defer wg.Done()` 让协程返回时把计数减一。`Wait()` 等计数归零。这里有两个任务，但只启动一个工作协程，因此只登记一次。
4. **发送方负责关闭。** 发完任务先 `close(jobs)`，工作协程处理完最后一项才会退出 `range` 并调用 `Done`。如果先 `Wait` 再关闭通道，工作协程等下一项，主协程等工作协程退出，两边就会互相等待。

#### 2. 从一个工作协程扩展到多个

将上例启动协程的部分放进 `for range 2`，保留通道、发送和等待的位置。两个协程读同一个通道，每个任务只会交给一个接收者。空闲的协程可以马上取下一项，无需等待同一轮中最慢的实例。

在 [CheckReadinessBatch](internal/ops/batch.go) 里，通道发送的是任务下标，类型为 `int`。启动的工作协程数为 `min(limit, len(tasks))`。每个协程在上一项的 `CheckReadiness` 返回后才继续取新任务。

```text
tasks[0..5] ──► jobs ──┬──► 工作协程 1 ──► rows[i]
                       └──► 工作协程 2 ──► rows[j]
                                          ↓
                                   等待结束，按输入顺序读
```

预先分配的 `rows` 与 `tasks` 等长。每个下标只发一次，两个协程能写不同位置。不要让多个协程同时对同一切片执行 `append`。演示程序里多个 HTTP 服务共享同一份峰值计数，那里才用 `sync.Mutex` 保护短暂的计数操作。

#### 3. 运行六个本机 HTTP 服务

在 `backend/investigator` 目录运行[第三课](lessons/concurrency/main.go)。每个服务监听独立的本机随机端口，响应前等待约 150 毫秒。默认上限为 2。命令会同时打印上限、服务端实测峰值和整批耗时。

```powershell
go run ./lessons/concurrency -limit 1
go run ./lessons/concurrency -limit 2
go run ./lessons/concurrency -limit 6
go test -count=1 -v ./internal/ops -run '^TestCheckReadinessBatch'
```

当六个响应耗时接近时，上限为 1、2、6 对应的理想等待时间约为 900、450、150 毫秒，实测还包含服务启动和网络调度开销。三次查询都应显示 `api-03` 正在摘流。上限只对本次函数调用生效。两个同时运行的批次分别设为 10，合计最多可能有 20 个检查在执行。它也不限制每秒请求数。

#### 4. 检查取消和过期

- 单个检查失败时，原始错误保留在该行的 `Err`，其余检查继续。JSON 只输出实例 ID 和结构化结果。
- 父任务取消时，派发方停止发任务并关闭通道。检查器需要响应 `ctx`，工作池等它们退出后返回已完成的结果和批次错误。未开始的项保留为 `unknown / not_started`。
- 最先返回的样本可能在等待其他实例时过期。所有工作协程退出后，用同一个时刻再按 `maxAge` 判断整批样本。
- [单元测试](internal/ops/batch_test.go)用 `testing/synctest` 的虚拟时钟模拟 100 个任务，每个等待 1 秒，记录同时执行的检查数。这样可以检查是否真的达到上限、是否越界、每项是否只执行一次，无需在现实中等待 100 秒。

### 检查器第四课 · 数据竞争、Mutex、Atomic 和检查结果聚合

在 `backend/investigator` 下运行[计数实验](lessons/aggregation/main.go)。它只用内存样本。第三条命令会用上一课的本机 HTTP 服务做同样的汇总。

```powershell
go run ./lessons/aggregation
go test -count=1 -v ./internal/ops -run '^TestSummarizeReadiness$'
go run ./lessons/concurrency -limit 2
```

#### 1. 先拆开 readyCount++

多个协程访问同一块内存，其中至少一个写入，且没有同步机制为冲突访问建立先后关系，就可能出现数据竞争。普通整数的 `readyCount++` 可以用读、加一、写回三步理解。

| 顺序 | 协程 A | 协程 B | 共享值 |
|---|---|---|---|
| 1 | 读到 7 | | 7 |
| 2 | | 读到 7 | 7 |
| 3 | 写回 8 | | 8 |
| 4 | | 写回 8 | 8 |

`wg.Wait()` 让汇总方等到所有写入结束，两个写入者之间依然可以发生冲突。打开[计数代码](lessons/aggregation/counters.go)，先读 `splitUpdate`。它用两个等待组固定执行顺序，让两个协程先各自读取 7，再分别写回 8。实验特意使用原子读写，单次操作都安全，完整的加一仍会丢失一次更新。这属于逻辑上的竞态条件。`go test -race` 能报告运行时遇到的数据竞争，逻辑结果还要靠断言验证。

#### 2. 再读 countConcurrent

```go
mu.Lock()
locked++
mu.Unlock()

atomicCount.Add(1)
```

- **Mutex** 保护一段需要互斥执行的代码。所有涉及同一份共享状态的并发读写都要遵守同一把锁。第三课的 `requestCounter` 用它一起保护 `active` 和 `peak`。等待 HTTP 时不要一直持锁。
- **Atomic** 适合独立的计数器。`atomic.Int64.Add(1)` 一次完成读、改、写，`Load()` 读取当前值。分开调用 `Load` 和 `Store` 会留下并发写入的空隙。分别读几个原子计数，也不能保证它们反映同一时刻的状态。
- **本课的最终报告** 在 `CheckReadinessBatch` 返回后由一个协程生成，既有所有结果行，也不再有并发写入。直接遍历可以同时维护多个计数和异常名单。演示用的并发计数器只为比较原理，实际汇总无需再为每行启动协程。

#### 3. 对照清单汇总

先读[用例](internal/ops/summary_test.go)中的 `missing_report` 和 `at_min_ready`，再读 [SummarizeReadiness](internal/ops/summary.go)。传入同一服务的预期实例 ID、已完成时效检查的一批结果以及 `minReady`。调用方负责先限定环境、应用和服务，跨应用的同名 ID 无法仅凭字符串区分。

1. 登记清单中的每个 ID，得到稳定的分母 `Expected`。空清单、重复的清单 ID、非法下限和清单外的报告会报错。
2. 按 ID 合并报告。相同结论重复送达只算一份，结论冲突时保留未知。缺少时间戳、检查错误和无效状态也不能计入就绪。
3. 按清单顺序汇总。`Observed = Ready + NotReady`，`Expected = Observed + Unknown`。异常名单分别放在 `NotReadyIDs` 和 `UnknownIDs`。

| 3 个副本，MinReady 为 2 | 已观测 | 就绪 | 未就绪 | 未知 | 副本健康 |
|---|---:|---:|---:|---:|---|
| 全部就绪 | 3 | 3 | 0 | 0 | `healthy` |
| 第三个明确摘流 | 3 | 2 | 1 | 0 | `degraded` |
| 第三个超时 | 2 | 2 | 0 | 1 | `unknown` |
| 两个明确未就绪，第三个缺测 | 2 | 0 | 2 | 1 | `unhealthy` |

最后一行即使未知实例就绪，最多也只有一个可用。`Ready + Unknown` 只用来推算可能的上限，不能当作确认就绪数。这里仅评估服务副本，网关路由、摘流后的容量和变更授权需要另外检查。

在已配置 cgo 和 C 编译器的环境中，用 `go test -race -count=10 ./lessons/aggregation ./internal/ops` 重复验证并发代码。

### 第五课 · 策略引擎的输出 Decision 和 PolicyResult

**先用两个实例推一遍。** `api-01` 和 `api-02` 都就绪，`MinReady=2`。第四课得到 `healthy`，说明现在两个副本都正常。如果申请摘掉 `api-01`，剩下的就绪数是 `2 - 1 = 1`。普通流程要求摘流后至少保留两个，因此这条规则给出 `deny`。同一个服务可以同时满足「当前健康」和「当前不能摘流」。

策略引擎（Policy Engine）用规则评估一个具体请求。输入包括操作、目标、可信身份、当前观测和策略配置。固定输入与规则版本后，应当能重复得到同一结论。CLI 和 Agent 都可以提出请求，宿主程序负责取证、调用策略并落实结论。本节只练习表达和校验输出，下面用手写样本，还没有自动评估摘流条件。

**第一步，读 [Decision](internal/ops/policy.go)。** `type Decision string` 定义了一个新的 Go 类型。三个常量给合法值命名。Go 仍允许写出 `Decision("approved")`，所以还要用 `Valid()` 逐一匹配。函数签名中的 `(d Decision)` 是接收者，调用 `d.Valid()` 时，方法就拿到了要检查的那个值。

| 结论 | 普通流程怎么处理 |
|---|---|
| `allow` | 本条策略通过，继续检查其他必要条件 |
| `require_approval` | 暂停，等待可信审批和复检 |
| `deny` | 停止本次普通请求，普通确认不能解除拒绝 |

**第二步，给结论附上原因。** 这段代码在 `ops` 包内构造刚才的结果。`Decision` 让程序选择分支，`Reason` 记录触发结论的原因码，`Risks` 列出可能的后果。切片可以留空，也可以列出多个风险。

```go
result := PolicyResult{
    Decision: DecisionDeny,
    Reason:   "below_min_ready",
    Risks:    []string{"reduced_availability"},
}
```

**第三步，分开判断格式和放行。** `result.Valid()` 要求决策合法、原因非空、已列出的风险没有空白项。`result.Allowed()` 要求整份结果有效且决策明确为 `allow`。缺失或错误的结果默认不放行，这就是失败关闭（fail closed）。这两个方法只处理可信引擎的输出，无法认证发送者、验证规则计算或证明审批已完成。模型输出的 JSON 不能直接用来授权。

在 `backend/investigator` 目录运行[表驱动测试](internal/ops/policy_test.go)。读 `below_min_ready` 和 `missing_reason` 时，对照最后两列。

```powershell
go test -count=1 -v ./internal/ops -run '^Test(DecisionValid|PolicyResult|PolicyResultJSON)$'
```

| 测试样本 | 决策 | 结果有效 | 本条策略放行 |
|---|---|---|---|
| `read_only` | `allow` | true | true |
| `waiting_for_human` | `require_approval` | true | false |
| `below_min_ready` | `deny` | true | false |
| `missing_reason` | `allow`，但没有原因 | false | false |

**紧急授权（Break Glass）单独留痕。** 上例的普通策略仍保留 `deny`。将来若具备应急权限的人申请例外，需要另行核验身份，关联原决策，并记录操作人、时间、目标、操作、例外理由、有效期、复检和执行结果。`below_min_ready` 解释规则为何拒绝，操作人还要解释为什么此时必须破例。`break_glass` 不能作为第四种决策值来放行。本课没有接入审批、审计存储或执行器。

### 第六课 · 用 EvaluateDrain 预演一次摘流

摘流的目标是让实例停止接收新请求。本节只算一条规则，假设将目标从可用副本中移除，剩下的就绪数还能满足 `MinReady` 吗？先看[服务清单](lessons/drain/service.json)和[模拟观测](lessons/drain/main.go)。`api-01` 和 `api-02` 就绪，`api-03` 明确未就绪，`min_ready=2`。在 `backend/investigator` 下运行以下命令。每一次都是独立的假设，不会改变下一次的输入。

```powershell
go run ./lessons/drain -target api-01
go run ./lessons/drain -target api-03
go run ./lessons/drain -target api-99
go run ./lessons/drain -target api-03 -age 30s
go run ./lessons/drain -target api-03 -age 31s
```

| 预演 | 剩余就绪 | 结论 | 原因 |
|---|---|---|---|
| A 摘 `api-01` | 2 − 1 = 1 | `deny` | `below_min_ready` |
| B 摘 `api-03` | 2 − 0 = 2 | `allow` | `min_ready_met`，没有多余副本 |
| C 摘 `api-99` | 停止计算 | `deny` | `target_not_in_service` |

**第一步，设计输入。** 试着只看第四课的汇总。`api-01` 和 `api-99` 都不在异常名单中，却只有前者属于这个服务。汇总里也没有逐条采样时间。为了回答成员和时效问题，[DrainInput](internal/policy/drain.go) 需要四项输入。

| 字段 | 由谁提供 | 为什么需要 |
|---|---|---|
| `Service` | 宿主从授权清单选定的一个 `inventory.Service` | 一起提供成员、最低就绪数和探针有效期 |
| `TargetID` | 请求中的实例 ID | 在这个服务内验证成员身份 |
| `Rows` | 同一服务、同一清单版本的批量检查结果 | 每条保留实例 ID、样本时间、状态和错误 |
| `Now` | 宿主提供的评估时刻 | 同一时刻复核所有样本，也能回放边界场景 |

只有演示程序用 `-age` 模拟时间。真实调用需要宿主保证清单和样本来自同一环境、应用、服务和批次。仅凭 `InstanceID` 没法区分两个应用中同名的实例。`inventory` 已依赖 `ops`，因此由 `policy` 同时导入两者，避免循环依赖。

**第二步，先确认成员，再复核观测。** 读 [EvaluateDrain](internal/policy/drain.go)。先校验服务和目标格式，再按清单检查成员。接着复制观测切片，用 `AsOf` 复核有效期，交给 `SummarizeReadiness` 按 ID 去重和处理冲突。这样调用方无法同时提供两份相互矛盾的摘要和明细。上面最后两次运行只改变评估时刻。有效期恰好 30 秒时仍可用，到 31 秒连「未就绪」这条证据也过期了。

**第三步，推演剩余数量。** 按[多网关计划](../../docs/superpowers/plans/2026-12-26-af-multi-app-and-handover.md)的完整观测要求，目标未知返回 `target_unknown`，其他成员未知返回 `incomplete_observations`，都停止普通流程。只有确认目标存在且全员状态确定，才可以用下面的排除法。

```go
remaining := summary.Ready
if !slices.Contains(summary.NotReadyIDs, in.TargetID) {
    remaining--
}
```

目标已未就绪时仍要比较 `remaining` 和 `MinReady`。例如只有 `api-01` 就绪，摘 `api-03` 后仍只有 1 个，不能放行。恰好达到下限时附带 `no_spare_capacity`，提醒调用者没有余量。

**第四步，读两个返回值。** 清单格式错误、时间缺失或混入清单外的观测会返回 `error` 和无效结果。输入可解释但策略不通过时返回带原因的 `deny` 和 `nil`。两者都不能继续。`allow` 也只说明本条副本数量规则通过，真实摘流仍需检查各入口、流量容量、审批与执行前复检。

```powershell
go test -count=1 -v ./internal/policy -run '^TestEvaluateDrain'
```

从[表驱动测试](internal/policy/drain_test.go)的 `TestEvaluateDrain` 开始。再对照 `TestEvaluateDrainCapacity` 中的 `three_ready_leave_two`，看同一个目标从未就绪变成就绪后，为什么两次预演都剩两个就绪副本。

### 第七课 · 用 Policy 和 AllOf 组合摘流策略

**先预测结果。** 对 `api-01` 先检查「需要人工审批」，再检查「摘流后至少保留两个就绪实例」。第一条要求审批，第二条会拒绝。若在第一次看到 `!got.Allowed()` 时就返回，调用方会误以为只差一次确认。普通流程应该在容量不足时停止。

**第一步，找到变化的部分。** 第六课的 `preview` 负责准备请求，以前固定调用 `EvaluateDrain`。策略模式把具体判断交给一个可替换的对象。调用方只需要知道怎样问，组装程序负责选择问谁。这里先限定为摘流，不给每种未来操作都预留字段。

```go
type Policy interface {
    Evaluate(in DrainInput) (ops.PolicyResult, error)
}
```

这是第七课的最小接口，第八课会再加 `Name() string`。读[接口和两条策略](internal/policy/policy.go)。`DrainCapacity{}.Evaluate(in)` 直接复用 `EvaluateDrain(in)`。`RequireApproval{}` 表示这次请求必须经过人工确认，它只返回待审批的结论。两者都实现了接口要求的方法，Go 就允许把它们赋给 `Policy` 变量。空结构体 `struct{}` 表示规则本身无需保存额外配置。

**第二步，把不同实现交给同一个调用方。** 在[离线实验](lessons/drain/main.go)里，`runPreview` 选择规则并在简洁输出模式下传给 `preview`。这就是第一课学过的依赖注入。`preview` 始终只调用一次 `rule.Evaluate(in)`。

```go
var rule policy.Policy = policy.DrainCapacity{}
rule = policy.AllOf{rule, policy.RequireApproval{}}
```

第二行右侧的 `rule` 仍然是原来的容量规则。`AllOf` 的底层是 `[]Policy`，它自己也实现了 `Evaluate`，于是单条和一组规则可以用同一个接口。这里策略模式解决替换问题，组合模式解决把一组当成一个来用的问题。

**第三步，逐条合并。** `AllOf` 按宿主给出的顺序评估同一份只读输入。遇到 `allow` 继续，遇到 `require_approval` 先记住，遇到 `deny` 立即停止。有效结论的优先级是 `deny > require_approval > allow`。空组、缺失的规则、规则报错或无效输出都会返回 Go 错误和空结果，不能沿用已有的放行结论。

同级取首个原因，已执行规则的风险按首次出现的顺序去重。顺序可能影响展示的原因和风险，拒绝之后的规则不会运行。组合结果只给出当前判断，不能当成完整的审批或审计记录。

**第四步，运行对照实验。** 在 `backend/investigator` 目录下运行。先固定目标切换规则，再固定规则切换目标。

```powershell
go run ./lessons/drain -target api-03
go run ./lessons/drain -target api-03 -require-approval
go run ./lessons/drain -target api-01 -require-approval
go test -count=1 -v ./internal/policy -run '^Test(Policies|AllOf)'
```

| 目标 | 按顺序得到的结论 | 最终结论 | 风险 |
|---|---|---|---|
| `api-03` | 允许 | `allow` | `no_spare_capacity` |
| `api-03` | 允许 → 需要审批 | `require_approval` | `no_spare_capacity` |
| `api-01` | 拒绝 → 跳过审批 | `deny` | `reduced_availability` |

[组合测试](internal/policy/policy_test.go)的 `TestAllOfDenyStops` 复现了五条规则的案例。网关等尚未接入的规则使用预设结果，最后多放一条一旦运行就会报错的规则，验证拒绝后确实停止。

`-require-approval` 只用来模拟增加审批要求。真实流程中，强制策略由可信宿主装配，Agent 不能删改。普通确认不能覆盖拒绝，应急授权另行核验并留痕。本实验不发起审批、不接入真实网关，也不执行摘流。

### 第八课 · 用 RuleResult 和 EvaluationReport 解释一次决策

**先看同一个拒绝的两份报告。** 在 `backend/investigator` 目录下运行。实验先检查容量，再检查审批要求，让两种模式的区别直接可见。省略 `-report` 仍然只输出最终结论。

```powershell
go run ./lessons/drain -target api-01 -require-approval -report fast
go run ./lessons/drain -target api-01 -require-approval -report full
```

| 查看哪个字段 | `fast` 执行前检查 | `full` 离线诊断 |
|---|---|---|
| 第一条容量规则 | `evaluated`，结果为 `deny` | `evaluated`，结果为 `deny` |
| 第二条审批规则 | `skipped`，没有结论 | `evaluated`，结果为 `require_approval` |
| `final` | `deny / below_min_ready` | `deny / below_min_ready` |

**第一步，给规则命名。** [Policy](internal/policy/policy.go) 增加 `Name() string`。`drain_capacity` 回答「哪条规则」，`below_min_ready` 回答「这次为何拒绝」。名称由规则提供，不能依赖执行结果，因为跳过的规则也要能辨认。相同类型可能出现多次，所以要保留顺序，不能只用名称当作 map 的键。

**第二步，读 [RuleResult](internal/policy/report.go)。** `Status` 记录评估过程，`Result` 复用第五课的业务判断。`evaluated` 包括拒绝和待审批。`skipped` 表示没有调用这条规则的 `Evaluate`。`failed` 表示评估失败，JSON 只保留 `error_code`，原始错误沿 Go 的 `error` 返回。子组的 `children` 保留各条子规则。

`Duration` 用 `*time.Duration`，序列化为纳秒。没有计时时指针是 `nil`，JSON 省略 `duration_ns`。计时器读到零时指针仍有值，JSON 保留 `0`。子组的耗时包含子规则，不能重复相加。报告中的 `evaluated_at` 来自 `DrainInput.Now`，对应判断观测是否过期的业务时刻。

**第三步，读 [EvaluateReport](internal/policy/report.go)。** `collect` 按顺序运行规则并生成记录。快速模式在拒绝或报错后只登记其余规则，待审批不会让它停止。完整模式继续评估所有只读规则。`combine` 只合并已有结论，不会再运行一次规则。相同级别保留首个原因，风险按首次出现顺序去重。`AllOf.Evaluate` 复用快速模式，旧调用方仍可只拿最终结论。

**第四步，验证失败路径。** 将目标换成格式非法的 `bad/id`。下面第一条命令预期以非零状态退出。查看第一条规则的 `error_code`，以及第二条规则是否仍有记录。

```powershell
go run ./lessons/drain -target bad/id -require-approval -report full
go test -count=1 -v ./internal/policy -run '^Test(EvaluationReport|RuleDuration)'
```

任一已评估规则报错时，报告保留明细，`Final` 为无效零值，JSON 省略 `final`。调用者须检查 `error`。完整模式可以多发现问题，不能用来绕过拒绝。

**记录与回放的边界。** 这份报告支持复盘本次评估过程。要按当时条件重新计算，还需要保存受控的输入快照、环境和应用范围、清单版本、规则版本和配置顺序。耗时会随运行变化。当前实验只输出本地 JSON，不保存审计日志、不发起审批、不执行摘流。

### 第九课 · 保存审计日志、回放旧判断、重新检查

假设上午摘流被拒绝，下午三个实例都恢复了。要解释上午的判断，就得保留当时的成员、容量下限、采样时间和规则。要知道下午能否继续，则需要重新取证。下面三个命令都只做评估，不执行摘流或审批。

| 命令 | 输入 | 调用检查器 | 对日志的影响 |
|---|---|---|---|
| `record` | 第六课的固定清单和模拟观测 | 否 | 追加一行，生成新 ID |
| `replay <id>` | 指定 ID 的历史快照 | 否 | 只读，重算并比较 |
| `recheck <id>` | 原目标、当前清单和当前规则 | 是，只访问临时本机 HTTP 服务 | 追加新行，`recheck_of` 指向原 ID |

**第一步，先运行实验。** PowerShell 在 `backend/investigator` 下执行。每次 `go run` 都启动新进程，确保回放真的从磁盘读回数据。

```powershell
$old = go run ./lessons/drain record | ConvertFrom-Json
$old.id
$old.report.final
$past = go run ./lessons/drain replay $old.id | ConvertFrom-Json
$past.match
$current = go run ./lessons/drain recheck $old.id | ConvertFrom-Json
$current.report.final
$current.recheck_of
go run ./lessons/drain replay $old.id
```

原场景中 `api-03` 未就绪，摘掉 `api-01` 后只剩 1 个就绪副本，低于 `min_ready=2`。第一次和最后一次回放都应得到 `deny / below_min_ready`，`match=true`。复查时三个本机服务都返回正常，摘流后还有两个就绪副本，容量通过，仍需人工审批，结论为 `require_approval`。

**第二步，读 [Entry 和 Store](internal/audit/record.go)。** 一行 JSONL 对应一次评估。`Scope` 记录操作者、环境和应用，`Snapshot` 保存当时的服务清单、目标、观测、模式和有序规则树，`Report` 保存第八课的结果。`observed_at` 是采样时刻，`evaluated_at` 是判断样本是否过期的时刻，`recorded_at` 是写入记录的时刻。运行耗时单独记录。

```go
type Store interface {
    Append(Entry) error
    Get(scope Scope, id string) (Entry, error)
}
```

调用方只需要追加和按范围查询。[JSONL](internal/audit/jsonl.go) 实现这两个方法。未来 SQLite 可以用唯一键和查询索引实现相同契约。接口不提供原地改写历史的操作。日志写入失败时，调用方收到错误，不能沿用内存里的放行结果。

**第三步，跟着 [Replay](internal/audit/replay.go) 还原输入。** 不接收模型、检查器或当前时间。根据记录中的版本、模式和规则树选择代码内已知的只读规则。未知版本或规则会报错，不能悄悄换成最新实现。`InstanceReadiness.Err` 默认不进 JSON，单独记录 `failed` 布尔值，防止失败的 `ready` 样本在回放中变成有效容量。快照不保存错误原文和探针自由文本。比较时递归忽略 `duration_ns`，其他结果（包括跳过状态和子规则原因）都要匹配。`match=true` 只说明这份输入能复现报告，无法证明文件未被改动。

**第四步，对照 [Recheck](internal/audit/recheck.go)。** 重新验证操作者范围、服务和目标是否仍在当前清单内，再运行由宿主绑定的检查器。旧日志没有提供可执行命令或探测地址的权限。[实验入口](lessons/drain/audit.go) 用 `httptest` 启动临时服务，通过真实的 `HTTPChecker` 获取当前状态。复查生成新 ID，保留历史记录。

**本地边界。** 教学身份固定为 `student`，范围为 `demo/shop`。数据写入 `os.UserCacheDir()` 下的 `agentforge/lessons/drain-v1/events.jsonl`，Windows 可用下面的命令查看。记录 ID 不作为文件路径。每行最多 1 MiB，遇到损坏或截断的行会报错并停止追加。仅支持单个写入进程，共享同一个存储实例的协程由互斥锁保护。查询与查重按行扫描。缓存可能被清理，文件是本地明文，尚无真实身份认证、防篡改归档或 SQLite 实现。不要在实验清单里放真实凭据。

```powershell
Get-Content -LiteralPath "$env:LOCALAPPDATA\agentforge\lessons\drain-v1\events.jsonl" -Encoding utf8
go test -count=1 -v ./internal/audit ./lessons/drain -run '^Test(JSONL|Replay|Recheck|AuditLesson)'
```

## 模块范围

本模块独立于 `backend/api` 与 `backend/ws`。模型协议、假模型和原有五个测试来自归档提交 `f5fde2e`，已更新模块路径。项目不依赖旧分支，归档测试中的文件工具名也只用于模拟消息。L0 不注册任何工具，示例不进入发布包。后续排障场景参考 [Step 7 取证记录](../../docs/logs/step-07-incident.md)。
