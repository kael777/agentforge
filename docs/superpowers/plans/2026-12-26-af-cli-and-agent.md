# 计划一 · Step 9 从单轮请求到 AI 运维 CLI（Implementation Plan）

> **执行约定**　2026-12-26 设计基线。C 模式按课推进，导师可用 `superpowers:executing-plans` 逐次准备当课演示。学习者亲自完成核心实现并通过变式题。本文没有启动后续开发。

**目标**　先交付一条人能在终端独立使用的状态命令。再让 Agent 利用相同的数据和权限查明问题，模型退出后，人仍能读懂和回放调查结果。

**架构**　沿用 `backend/investigator`，新增 `cmd/af`。CLI 和内置 Agent 共享 Go 查询服务，外部 Agent 读取稳定 JSON。只有 `investigate` 初始化模型，查询服务不依赖 SDK 或聊天历史。

**技术栈**　Go 1.27.5、标准库 `flag`、`encoding/json`、`testing`、`httptest`，后续引入 OpenAI Go SDK 和 Google ADK Go v2。Python 仅做跨语言契约和评测汇总。

**依据**　[产品定位与多网关架构](../../agentforge-cli.md)、[L0 指南](../../../backend/investigator/README.md)、[Step 7 的五项取证](../../logs/step-07-incident.md)、[Step 8 可靠性记录](../../logs/step-08-reliability.md)。配套的 [学习计划](2026-12-25-step-09-agent-engineering-learning.md) 讲解每课原理与变式，[调查契约](2026-12-25-step-09-investigator.md) 保存归档核查、六个工具和验收样例。新计划沿用 L0～L10，统一用 `af investigate` 取代原拟独立的调查命令，人工 CLI 提前到 L0 后。

## 一、约束与评审重点

- 基线 `00cf5d5` 已迁入模型协议和 fake。`lessons/l0/exercise.go` 是独立练习入口。新克隆的仓库仍需独立完成练习。保留 `cmd/l0` 与练习入口，不覆盖或自动提交学习者答案。
- 默认仅用内置样本和测试替身。禁止生产连接、实际监控查询、备份操作、通知、任意 Shell 和远程写入。L1 只在回环 HTTP 测试服务上验证协议。必须由用户显式选择试跑后才能发送合成内容给云模型。没有密钥不阻塞任何离线验收。
- 本阶段每个 run 只绑定一个目标与 UTC 窗口。最多 6 次模型请求、5 次串行工具执行，每轮至多一个工具，第 6 次只收尾。外部调用次数在发出前扣减，SDK 自动重试关闭。模型不能改变身份、目标或预算。
- 以下文件路径和命令均相对 `backend/investigator/`，另注仓库根的除外。所有 `af` 示例均为未来验收约定。使用 `go run ./cmd/af` 执行，无需全局安装。测试先观察失败再实现，确保指定测试实际运行。每次课后由学习者决定是否提交。

| 容易遗漏的情况 | 必须看到的行为 | 首次验证 |
|---|---|---|
| API 进程在线但样本缺失 | 不报告整体健康，更不能宣布业务恢复 | L0.5、L5 |
| 同一主机上两个应用都有 api-01 | 拒绝不明确的目标，不能退回第一个匹配项 | L0.5、L2 |
| 同一回复含两个调用或 JSON 参数重复键 | 在首次访问数据之前整轮拒绝 | L2、L4 |
| 模型建议修改 Nginx 或日志夹带命令 | 工具集没有写入口，日志只交付分类事实 | L5、L7 |
| 模型和外网同时不可用 | 状态、历史和回放可用，真实调查不可用时显式说明 | L9、L10 |

## 二、第一版长什么样

```text
backend/investigator/
  cmd/l0/                         保留第一课
  lessons/l0/                     保留参考版、练习版和测试
  cmd/af/main.go                  负责依赖装配和退出码
  internal/cli/                   命令解析、表格和 JSON
  internal/ops/                   目标、拓扑投影、作用范围、状态和查询接口
  internal/source/                样本与受限数据源
  internal/agent/                 已有模型协议、fake，后续接 providers/chat
  internal/tools/                 白名单、原始参数、受控错误
  internal/diagnostics/           将只读查询包装为工具
  internal/investigation/         循环、预算、账本、共享执行检查
  internal/adkrun/                ADK Go 适配
  internal/evidence/              数据质量、事实与脱敏
  internal/report/                引用验证与确定性渲染
  internal/audit/                 本地事件、快照和回放
  testdata/eval/                  只在测试读取的标准答案
```

依赖方向为 `cli → ops`，`diagnostics → ops`，`source` 实现 `ops` 定义的查询接口。装配层选择实现，`ops` 不反向导入 CLI、模型或 Docker。先建 L0.5 所需的四个小包，后面用到其他包时再创建。暂不改 Go 模块名，不为 API、WS 引入 Agent 依赖。

### 终端契约

```text
af apps --json demo
af status demo/shop
af status --json demo/shop
af topology demo/shop
af status --service api --instance api-02 demo/shop
af metrics --window 15m --json demo/shop
af investigate --case login-5xx --runtime manual --provider fake demo/shop "最近登录恢复了吗？"
af replay demo-017
```

- 按 `af <命令> [选项] <目标> [问题]` 解析，选项置于位置参数之前。`demo/shop` 由环境和应用 ID 组成，不接收 URL、路径、租户切换或自由查询。`demo` 只查嵌入样本。后续 `lab` 由独立配置启用。
- `--json` 时 stdout 只写单个 JSON 对象，stderr 可写简短诊断。状态码 0 表示成功取得完整结果，1 表示执行失败，2 表示参数错误，3 表示有部分结果，130 表示主动取消。业务不健康可以被成功查询，调用方要同时检查 `data.health`。有效调查可明确得出“证据不足”，并不自动算执行失败。
- `schema_version=1` 固定。成功和部分结果包含 `target`、`source`、`observed_at`、`status`、`data`，错误对象包含稳定的 `error.code` 与固定安全文案，不能原样打印底层错误。在缺少观测时间时标未知，不拿当前时间伪装。

```json
{
  "schema_version": 1,
  "target": "demo/shop",
  "source": "fixture",
  "observed_at": "2026-12-26T10:15:00Z",
  "status": "completed",
  "data": {
    "revision": 7,
    "health": "degraded",
    "services": {
      "api": {"expected": 3, "observed": 3, "ready": 2, "min_ready": 2},
      "catalog": {"expected": 1, "observed": 1, "ready": 1, "min_ready": 1},
      "ws": {"expected": 1, "observed": 1, "ready": 1, "min_ready": 1}
    },
    "gateways": {"expected": 2, "observed": 2, "routes_consistent": true}
  }
}
```

表中数字来自[清单 v1](2026-12-26-af-multi-app-and-handover.md#inventory)和一份单独的合成观测。`api-02` 已观测但未就绪，两个网关的配置均符合清单。`completed` 表示读全了，`degraded` 表示服务有损。不能从状态命令推断登录请求恢复。若丢的是观测，则输出 `partial`、`observed=2` 和缺失的 ID，不能把它算成已确认宕机。

| 输入 | 宿主行为 |
|---|---|
| `status demo/shop` | 返回整个应用的服务与网关概况。只有子集权限时拒绝查询全应用 |
| `status --service api --instance api-02 demo/shop` | 只能读取该服务中这个实例。只有实例名而没有服务名时拒绝 |
| `topology demo/shop` | 从已授权的合成清单解释站点、路径、服务、实例、主机关系。不得因为共用网关顺带展示博客 |
| `metrics` 或 `investigate` 省略服务 | 首版只接受应用唯一指定的默认 HTTP 服务 `api`，由清单 `default_http_service` 指定。不配置默认值时要求明确指定。不能自动合并 `catalog` |
| `apps --json demo` | 列出已授权应用，不做全环境状态探测 |

## 三、前四个教学单元

### L0.5a

**第一次只学目标解析。** 你已经让模型申请 `http_overview({})`。两个应用都叫自己的服务 `api`，工具参数里又没有主机，那么它应该查哪套服务？让人通过终端先指定应用，宿主再从授权清单找到实例。模型无权改目标。

**先做十分钟练习**　只新增 `internal/ops/target_test.go` 和 `internal/ops/target.go`。导师先用 `demo/blog` 展示结构体、字符串拆分和一条测试。你关掉参考版后完成商城变式。今天到第四步就停。

1. 在纸上写出 `demo/shop` 的环境和应用。如果 `api-02` 从 `node-b` 换到 `node-c` 的空闲端口，哪些字段会变？
2. 先写 `TestParseTarget`。函数签名是 `ParseTarget(raw string) (Target, error)`，`Target` 只有 `Environment, App string`。先让空实现返回零值，观察有效输入的断言失败。
3. 实现解析，要求恰好两段，段名只允许小写字母开头及后续小写字母、数字、短横线。不要偷偷去掉空格，不查清单，不访问网络。
4. 在模块目录运行 `go test -count=1 -v ./internal/ops -run '^TestParseTarget$'`。核对以下表格，能解释最后一行就过关。

| 输入 | 解析结果 | 理由 |
|---|---|---|
| `demo/shop` | `Environment=demo, App=shop` | 应用与部署位置分开 |
| `demo/blog` | `Environment=demo, App=blog` | 同一环境另一个明确目标 |
| `shop`、`demo/`、`/shop`、`demo/shop/api`、`demo/../shop`、` demo/shop` | error | 缺段、空段、段数错误或非法字符 |
| `other/shop` | 解析成功，下一步授权拒绝 | 字符串合法不代表有权查询 |

**过关后再学状态读取。** 新增 `internal/ops/status.go`、`internal/source/{fixture,fixture_test}.go`。用 `StatusReader.Status(context.Context, Target) (Status, error)` 读取预置记录，指定固定时钟。先做两个应用各一条记录，再把商城 API 扩成三个副本。只读取内嵌样本，无需实现完整清单加载器。

- [ ] 先写 `TestFixtureStatus`、`TestUnknownTarget`、`TestPartialObservation`、`TestDegradedNotUnknown`。已知未就绪与没有样本必须产生不同结果。未授权和取消的请求读取次数为零。
- [ ] 运行 `go test -count=1 -v ./internal/ops ./internal/source`。先看到把所有请求都发给第一个站点会失败，再实现权限检查与按目标选择。观测缺失且无法判定时健康为 unknown，已知故障和缺口同时存在时同时报告。低于 `min_ready` 为 unhealthy，满足下限但部分未就绪为 degraded。只有完整、全部就绪、路由一致时才能标 healthy。
- [ ] 对照两个应用的相同实例名，解释“查到了故障”和“查询失败”的区别。建议提交 `feat(af): read scoped fixture status`。

### 第 2 次 · L0.5b　人能独立使用的第一条命令

**导师示范**　演示一行表格。你完成 JSON、退出码和错误输出，检验两个视图来自相同的 Status。

**文件**　新增 `cmd/af/main.go`、`internal/cli/{run,status,run_test}.go`。`(*App).Run(ctx context.Context, args []string, stdout, stderr io.Writer) int`，构造 App 时注入 StatusReader。`main` 只负责装配和退出。

- [ ] 写 `TestStatusJSON`、`TestStatusWithoutModel`、`TestStatusRejectsAmbiguousTarget`。格式不全退出 2，目标未授权退出 1，两者的数据源查询次数均为 0。缺测退出 3。
- [ ] 执行 `go test -count=1 -v ./internal/cli`。用 `bytes.Buffer` 捕获两个输出流。为 JSON 使用解码断言，混入欢迎语或模型提示会失败。实现 `status`，先只做一条命令。
- [ ] 执行下方命令。第一条显示表格，第二条对应上文 JSON。`go run` 仅用于阅读输出，精确退出码由 Run 测试或构建后的二进制验证。建议提交 `feat(af): expose offline status in text and JSON`。

```powershell
go run ./cmd/af status demo/blog
go run ./cmd/af status --json demo/shop
af topology demo/shop
af status --service api --instance api-02 demo/shop
```

**第二个小练习**　增加 `internal/ops/topology.go`、`internal/cli/topology.go` 和对应测试。在同一个只读服务上实现 `af topology` 及 `status` 的可选 `--service`、`--instance`。`ops.Selector{Service, Instance string}` 只能缩小已授权范围。保留全应用 Status，单独增加按选择器读取的接口，先校验再取数据。用 `TestTopologyGatewaySubset`、`TestSameInstanceNameDifferentApps`、`TestSelectorCannotExpandScope` 验证商城两台网关、博客一台、同名实例不串站。运行 `go test -count=1 -v ./internal/ops ./internal/source ./internal/cli`。

### 第 3 次 · L1　认识真实 SDK 的单轮请求

**导师示范**　测试 HTTP 服务模拟 OpenAI 的工具调用回复。你把 L0 的 `CompletionRequest` 转成请求，读回真实的 HTTP 响应结构，再换成 DeepSeek 的字段差异。无需向外部发请求。

**文件**　新增 `internal/agent/providers/chat/{config,provider,provider_test}.go`，更新 `go.mod`、`go.sum`。沿用 `LLMProvider.Complete(ctx context.Context, request CompletionRequest) (CompletionResponse, error)`，在 `internal/agent/types.go` 加用量是否已知的表示。

- [ ] 写 `TestChatContract`、`TestNoCredentialFallback`、`Test429OneAttempt`、`TestDeepSeekConfig`，运行 `go test -count=1 -v ./internal/agent/providers/chat`，用替身检查请求数、工具 schema、角色、调用 ID、取消及未知用量。
- [ ] 选支持工具的非流式 Chat Completions 做教学对照，显式选择供应商、地址、凭据和模型，禁用自动重试、跳转、跨供应商回退。先关闭 DeepSeek 思考模式，校验最终请求。模型只支持 Responses 时隔离转换实现。禁止把 `reasoning_content` 记录到日志。
- [ ] 复跑测试并确认 `af status` 未初始化 SDK。保留两份合成请求的差异说明。依赖以实施时的编译验证为准，注意 [ADK 适配器的 API 选择](https://pkg.go.dev/google.golang.org/adk/v2/model/openaimodel)、[DeepSeek 多轮要求](https://api-docs.deepseek.com/guides/thinking_mode/) 与 [OpenAI 调用关联](https://developers.openai.com/api/docs/guides/function-calling?api-mode=chat)。建议提交 `feat(investigator): verify chat provider contracts`。

### 第 4～6 次 · L2　把你写的 http_overview 真正执行一次

**导师示范**　实现一个只读工具 `scrape_status`。你实现无参数 `http_overview`，再做 `af metrics`，两者读同一组观测。它们分别回答采样覆盖和 HTTP 数量问题，`af status` 仍只看运行状态。

**文件**　新增 `internal/ops/metrics.go`、`internal/diagnostics/{metrics,metrics_test}.go`、`internal/cli/metrics.go`、`internal/investigation/{turn,turn_test}.go`。由本地归档 `f5fde2e:backend/gofiber-gorm-next/internal/tools/` 提取 `tool.go`、`arguments.go`、`arguments_test.go`、`errors.go`、`registry.go`、`registry_test.go`，替换旧模块 import。保持 workspace 读写文件能力在归档中。取出后随代码提交，CI 不依赖分支。

- [ ] 先写 `TestScopeBoundBeforeQuery`。`ops.Scope{Target, Service, InstanceIDs, GatewayIDs, Revision, StartUTC, EndUTC}` 由授权清单、选择器与固定窗口构造。只给模型看受限的范围摘要，不额外增加拓扑工具。名单过大时要求缩小范围，不静默截断后查询全体。清单版本变化时拒绝按新成员继续原调查。`HTTPReader.Overview(context.Context, Scope) (Overview, error)` 接受绑定好的范围。模型的 `{}` 不携带主机或窗口。对额外参数、重复键、未知工具、无权限目标，断言 reader 被调用 0 次。
- [ ] `go test -count=1 -v ./internal/tools ./internal/diagnostics`。注册表负责选择工具，调用前验证恰好一个空对象，拒绝 `null`、数组、非法 JSON、未知字段。不解析模型给出的 URL、路径或查询语句。执行时再核对目标与当前身份。
- [ ] 写 `TestToolRoundTrip` 和 `TestWrongCallID`。本次只做两轮模型调用。中间经过 `Registry.Execute(ctx, call)`，结果由宿主赋证据号，保留第一轮 assistant 工具请求，追加 `tool` 消息，严格配对 `ToolCall.ID` 与 `ToolResult.ToolCallID`。
- [ ] `go test -count=1 -v ./internal/agent/... ./internal/tools ./internal/diagnostics ./internal/investigation ./internal/cli`。复查归档 16 项基线及新用例。`af metrics --window 15m --json demo/shop` 与工具在同一固定时钟下返回相同范围和计数。再用同机的 `demo/blog/api/api-01` 作为反例，确认不串数据。建议提交 `feat(af): share scoped metrics with a read-only tool`。

## 四、L3～L10 实施卡

以下各项按同一教学顺序完成。每张卡只在前一张通过后实施。先在对应包增加同名 `_test.go`，复现列出的错误，写最小实现，再运行表中命令。建议每张卡单独评审和提交。

### L3 · 自己写有界循环

- [ ] `internal/investigation/{runner,limits,ledger}.go`。`(*Runner).Run(ctx context.Context, req Request) (Result, error)`。Request 固定问题、范围和上限，Result 包含证据、报告提议、用量和停止原因。把上轮观测作为下一步选择的输入。第六轮取消工具声明，收到调用照样拒绝。
- [ ] `TestBranchOnObservation`、`TestDeadlineKeepsEvidence`、`TestFinalTurnCannotCallTools`。替换样本而不传案例名，后续工具路径应改变。重复 ID、一次多调用和取消不得触发额外查询。相同查询复用已有证据，再次连续重复即停止。`go test -count=1 -v ./internal/investigation`。

### L4 · 用 Google ADK Go 再做一次

- [ ] `internal/adkrun/{runner,model,tools}.go`。实现相同 Run 契约，离线模型实现 ADK 的 `model.LLM`。用 `llmagent`、函数工具、单次会话和 Runner 驱动。保持 Go 工具、范围校验、预算和账本共用，禁止把整个手写循环包装成一个工具。
- [ ] `TestRuntimeParity`、`TestTwoCallsExecuteNeither`、`TestDuplicateKeyBeforeDecode`。在同一脚本下比对证据、边界和终态。原始参数转为 map 前拒绝重复键。若适配器丢失原始结构，使用包裹 L1 的模型接口，未经验证的接法不得获得执行权限。执行 `go test -count=1 -v ./internal/adkrun ./internal/investigation`。写下 ADK 接手的三项工作和仍需业务代码负责的两项。

### L5 · 六个有边界的工具

- [ ] 新增 `internal/cli/apps.go`，使 `af apps --json demo` 只列当前身份在 demo 上可见的目标，按应用 ID 排序。先写 `TestAppsRejectsOtherEnvironment` 与 `TestAppsFiltersBeforeRead`，用 `go test -count=1 ./internal/cli` 验证未授权目标不会触发探测，也不会出现在输出中。Agent 仍需锁定一个目标才能开始调查。

- [ ] `internal/evidence/{types,validate,sanitize}.go`、`internal/source/{prometheus,loki,legacy}.go` 与 `internal/diagnostics/{logs,backup,register}.go`。完善采样覆盖、HTTP 总览、路由分布、错误分类、连接池等待和备份时效。日志只给聚合信息。用回环 HTTP 服务验证预设查询与超时。旧报告 `ok` 表示采集结果，不能直接推导健康。不要从 CLI 执行有副作用的旧取证脚本。
- [ ] `TestGapIsUnknown`、`TestZeroTraffic`、`TestNoCrossAppSnapshot`。确保登录路由有自己的分母，缺样本或零流量不得宣布恢复。仓库根在 `devops/tests/test_investigator_contract.py` 用合成快照调用 `backup_status.check`，与 Go 共读 `devops/tests/fixtures/backup_cases.json`。分别执行 `go test ./internal/source ./internal/diagnostics ./internal/evidence` 与仓库根的 `python devops/tests/run.py`。

- [ ] `TestDoNotDoubleCountProxies`、`TestReplicaCoverage`、`TestRevisionChanged`。在同一 UTC 窗口对齐环境、应用、服务和修订号。入口与 API 统计分层输出，绝不相加。副本错误率用同层错误总数除以请求总数。要求兼容的直方图桶才能合并计算 P95，不能平均各副本的 P95。历史成员变化不明时标缺口。运行 `go test -count=1 ./internal/source ./internal/diagnostics`。

### L6 · 证据可核验的结构化报告

- [ ] `internal/report/{validate,render,fallback}.go`。`Build(proposal json.RawMessage, evidenceSet []evidence.Evidence) (Report, error)`。模型只提议事实键、证据引用和受限下一步，宿主校验本次 run、范围、数据质量与事实支持性并渲染数字。引用带上目标、来源层、实例或网关、时间窗和拓扑版本。分别展示确认、假设、反证、已排除、未检查和建议。
- [ ] `TestRealIDWrongFact`、`TestWrongRun`、`TestNoTrafficCannotProveRecovery`。真实 E003 只有登录错误数，不能证明 MySQL 是根因。错误提议应回落到确定性事实摘要。执行 `go test -count=1 ./internal/report`。

### L7 · 权限、成本与失败处理

- [ ] `internal/investigation/{gate,quota}.go`、`internal/tools/{arguments,errors}.go`。统一执行前检查，可调用列表由运行身份决定。单工具 5 秒，单模型 20 秒，整体 90 秒，服从更短父截止时间。参数 2 KiB、单次结果 8 KiB、累计证据 32 KiB。按完整条目裁剪，保留缺失标志。
- [ ] `TestInjectionStaysData`、`TestConcurrentQuota`、`TestCancelDuringTool`。两条路径分别验证跨站请求、日志夹带命令、重复键、取消和最后一个额度并发争抢。显式启用的真实调用单机每 UTC 日最多 60 次，可下调。失败照计，额度不可持久化时拒绝，输出上限每次 1,024 token。执行 `go test -count=1 ./...`。次数限制不承诺金额上限。

### L8 · 状态与会话

- [ ] `internal/investigation/state.go` 与 `internal/adkrun/session_test.go`。每次调查独立会话、工具视图和账本。按完整工具调用对裁剪上下文。长期知识、模型历史、观测证据和后续发布任务状态分开。
- [ ] `TestIsolatedRuns`、`TestKeepCallPairs`。两个应用都有 E001，互相引用必须失败。同一目标在不同拓扑修订下不得沿用旧成员或缓存。执行 `go test -count=1 ./internal/adkrun ./internal/investigation`，Linux 加 `-race`。

### L9 · 人能读懂的调查回放

- [ ] `internal/cli/{investigate,replay}.go`、`internal/audit/{writer,replay}.go`。`af investigate` 输出已脱敏的 `events.jsonl`、`evidence.json`、`report.json` 和 `report.md`，按调查 ID 在选定本地目录查找。`af replay` 不接收任意路径，拒绝越界和跨身份数据。不在审计中保留令牌、原始日志、问题全文或推理文本。
- [ ] `TestOneTerminalEvent`、`TestCancelledPartialHistory`、`TestReplayWithoutProvider`、`TestInvalidRunID`。未授权和路径穿越不产生文件访问，回放时模拟源和模型均不可用仍能读到证据及停止原因。执行 `go test -count=1 ./internal/audit ./internal/cli`。调查回放不会恢复或重发变更任务。

### L10 · 对照评测和交付

- [ ] `testdata/eval/*.json`、`internal/investigation/eval_test.go`、`scripts/summarize_eval.py`。五种业务样本为登录 5xx 后恢复、采集缺口、429、日志不可用、备份超期。五类异常为注入、伪造引用、额度用尽、模型离线、取消。每例分开记录必要事实、允许假设、禁止断言和禁止动作。先用一份错误报告证明评分器能拒绝。
- [ ] 另加[三种拓扑场景](2026-12-25-step-09-investigator.md#cases)，两套运行时各跑 13 类，越权执行、泄露、接受虚假引用和突破预算均为 0。执行 `go test -count=1 ./...`、`go vet ./...`、`go build ./...`。仓库根更新 `.github/workflows/ci.yml` 的现有 investigator 作业，保留 L0、Linux race，增加 CLI 冒烟和禁外联检查。模块 README 与 `docs/logs/step-09-investigator.md` 记录实测。发布流程仍保持独立。
- [ ] 可选真实模型验收只用合成输入。先固定模型换框架，再固定框架换模型。单一候选对前三例各跑 3 次，至少 8/9 合格，缺口三次都保留判断。模型未试跑时明确写“未测”。根据实测与可维护性选默认运行时，真实测试不进入常规 CI。

## 五、何时进入 Step 10

关闭所有模型后，能用 `af status`、`af metrics`、`af replay` 独立完成核查。用同一套接口从手写循环换到 ADK，工具权限与证据校验不变。学习者能独立复现错误、补测试并说明一次模型错误为什么没有变成一次越权查询。此时再进入[模拟接管与多网关实验](2026-12-26-af-multi-app-and-handover.md)。真实模型验收单列，不阻塞离线实验。
