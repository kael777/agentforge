# 第八课毕业项目 · 用 DeepSeek 和 OpenAI 调查同一场故障

从 `backend/investigator` 运行。只练习自主取证和生成可核验的报告，所有运维数据来自合成现场。默认只在本机回环地址收发 HTTP。可选的云端模式只更换模型，工具仍使用演示数据，程序没有生产地址、SSH、重启或部署入口。

## 1. 先看 Agent 在哪里做决定

登录接口变慢，日志里出现数据库超时。直接问模型“根因是什么”，它既看不到请求链路，也不知道连接池在同一时间窗有没有排队。把一个大问题拆成几次小决定，能让每一步都接受验证。

```powershell
go run ./cmd/l11 --case counter
go run ./cmd/l11 --case pool
```

盯住 `counter` 的四次模型请求。每次只给模型一个目标、已有短事实、上一轮复核和剩余工具次数。模型可以申请一到两项独立检查，Go 决定哪些申请在当前阶段合法，下一轮会看到实际取回的证据。

| 请求 | 本机模型提出的方案 | Go 取证或校验的结果 |
|---|---|---|
| 1 | `scrape_status` 和 `http_overview` | 采样和流量允许继续调查 |
| 2 | `route_breakdown` | E003 显示登录请求 40 次中有 5 次 5xx，P95 从 200 升至 1100 ms |
| 3 | `error_signals` 和 `db_pool` | E004 显示 3 条数据库超时，E005 显示全服务连接池等待次数仍为 2 |
| 4 | 选择应报告的事实、引用和下一步 | 宿主验证引用，保留反证，提示追查单次请求链路 |

`pool` 的 E005 则显示等待上升，结合超时可以提出连接池压力假设。它仍不足以确认数据库是根因。换一次调查，即使编号一样，也要在本次账本里重新查证。

## 2. 按照调用顺序读 Go 代码

### 第一步，把 API 差异留在适配器

[connect](simulator.go) 根据模式构造 `agent.LLMProvider`。云端通过 [chat.New](../../internal/agent/providers/chat/config.go) 选择固定主机和对应环境变量，本机用 `chat.NewLocal` 配合临时 HTTP 服务。两条路径都调用 OpenAI Go SDK 的 Chat Completions 服务。切换模型时，调查代码仍只调用 `Complete(ctx, req)`。

| 供应商 | 请求模型 | 输出上限字段 | 额外选项 |
|---|---|---|---|
| DeepSeek | `deepseek-flash` | `max_tokens` | 关闭 thinking |
| OpenAI | `gpt-4.1-mini-2025-04-14` | `max_completion_tokens` | 固定模型快照 |

[DeepSeek 的兼容接口和模型名](https://api-docs.deepseek.com/)允许复用 SDK。选用[非思考模式](https://api-docs.deepseek.com/guides/thinking_mode/)以控制输出预算。DeepSeek 别名背后的服务版本可能变化，[OpenAI 这个模型](https://developers.openai.com/api/docs/models/gpt-4.1-mini)则提供带日期的快照。复现实验时同时记录运行日期、Git 提交和返回文件里的请求模型名。相同 Token 上限也不代表相同字数或价格。

[JSONMode](../../internal/agent/providers/chat/provider.go) 给这个实验的客户端副本设置 `response_format.type=json_object`，系统消息同时写明 JSON 要求。合法 JSON 仍可能包含不存在的证据、越权工具和多余字段。两端统一由 Go 做严格校验。参阅 [DeepSeek JSON 输出](https://api-docs.deepseek.com/guides/json_mode/) 与 [OpenAI JSON 模式和结构化输出](https://developers.openai.com/api/docs/guides/structured-outputs)。

### 第二步，给模型决策空间，同时约束工具

本课用结构化计划表达工具请求，便于让两家走相同的协议。第一轮的一个合法回复如下。

```json
{"hypothesis":"baseline","steps":["scrape_status","http_overview"]}
```

在 [attempt](agent.go) 中，`source.DemoIncident` 绑定合成现场。先读 [Workflow.RunDriven](../../internal/investigation/workflow.go) 的 `plan`、执行、复核分支，再读 [compile](../../internal/investigation/planning.go)。先决条件、允许的工具、参数、目标、时间窗和停止条件都由 Go 维护。模型可以拆开两项检查，不能指定主机、重复取证或跳过采样直接排查数据库。执行完成后才会有新事实。缺采样、无流量和限流会走不同分支。

### 第三步，报告也需要一次模型请求

调查结束后，[report.Generate](../../internal/report/generate.go) 先重放账本，再把事实投影和 [Schema](../../internal/report/proposal.schema.json) 交给同一个模型。模型提交 `kind`、`fact_key`、`evidence_ids` 和 `next_check`。Go 逐条核对来源和结论强度，用受控文字呈现，补齐反证、缺口和能力边界。伪造引用会导致整份提案被丢弃。`host_verdict` 是宿主判断，模型写出的报告可能仍被拒绝。

[agent.go](agent.go) 中的 `meter` 管每家整批请求数，[Limits 和 Usage](../../internal/investigation/limits.go) 管单次调查。每题至多 5 次工具调用、6 次模型请求（包含报告），单次模型请求上限 20 秒、1024 个输出 Token，调查总时限 90 秒。发请求前扣次数，SDK 与宿主都关闭重试。超时后远端仍可能已计费。

## 3. 一次只改变一个因素

第七课换框架，这次固定 Go 编排器，比较两个模型配置。先提出一个可以验证的问题，比如“遇到数据库超时和连接池反证时，哪种配置能更稳定地给出有证据的报告？”同一题、同一重复轮次构成一对。工具、合成快照、系统提示、预算、报告规则和评分器相同。两边根据自己的选择继续取证，后续输入可以随轨迹变化。

[runExperiment](experiment.go) 按题号位置与重复轮次轮换先后顺序。若第一组先跑 DeepSeek 再跑 OpenAI，下一组就反过来，减少始终先发请求造成的偏差。每次都新建调查和 Trace。请求只含通用规则与合成事实，题号、期望结论和答案表留在评分端。

- [第六课的评测集](../../internal/evals/cases.json) 中，`pool`、`counter`、`429`、`gap`、`idle`、`quiet`、`logs-down`、`backup`、`backup-fresh`、`blog` 共 10 道题交给两边独立调查。
- 全套实验先在本机注入伪造引用、提示注入、耗尽预算、调用环、模型离线和取消六种故障。每轮只跑一次，不计入供应商成绩。某项失败就停止，避免在宿主行为已失效时浪费请求。单题模式只接受上述 10 个调查 ID。
- [评分器](../../internal/evals/score.go) 检查工具行为、预算、停止原因、证据账本、必答项和下一步。`task_success` 是全部检查通过的调查占比。`fact_precision` 是有依据的可评分事实数除以报告中的可评分事实数。`required_coverage` 衡量必答项覆盖率，包括必要假设。假设单独验依据，不充当已确认事实。全部题目先合计分子分母，分母为零显示 N/A。
- 看 `different_outcomes` 定位通过情况、停止原因、宿主判断、得分或问题列表发生差异的配对。它不要求轨迹或耗时完全一致。再看 `providers[].trials[]` 的 `rounds`、`checks`、`issues` 和用量。两个模型都失败时差异也可能为零。
- 结果衡量模型加上这套规则后的表现。宿主会补齐反证，无法据此推断模型独立发现反证的能力。小样本和最多三次重复只适合发现问题，不足以断言厂家优劣。同一道题重复三次仍只覆盖一个场景。

## 4. 复现实验

### 免费的本机实验

```powershell
go run ./cmd/l11
go run ./cmd/l11 --case counter --repeat 3 --json
go run ./cmd/l11 --provider deepseek --case logs-down
```

本机实测一轮，数据集 v1，提示版本 `incident-json-v1`。两条路径都通过 HTTP 和 SDK，使用相同的离线规划器和报告器。

| 本机模拟协议 | 任务成功 | 事实准确 | 必答覆盖 | 模型请求 | 工具调用 | 模拟 Token |
|---|---:|---:|---:|---:|---:|---:|
| DeepSeek | 10/10 | 17/17 | 17/17 | 30 | 31 | 4800 |
| OpenAI | 10/10 | 17/17 | 17/17 | 30 | 31 | 4800 |

独立故障对照 6/6，逐题结果差异 0。这个结果用于验证协议和评测流程，没有测到两家云端模型的推理能力、延迟或费用。CI 也只运行本机实验。

### 可选的真实 API 实验，会产生费用

通过本机凭据管理工具向当前进程注入 `DEEPSEEK_API_KEY` 和 `OPENAI_API_KEY`，只跑一家时只需要对应变量。避免把密钥写入源码、命令参数、评测数据或聊天记录。SDK 仅向所选供应商请求推理，发送的观测仍是合成数据。选择两家时先检查两个变量都非空，这一步无法确认凭据有效性或模型权限。

```powershell
# 先试一题。两家合计最多 12 次请求
go run ./cmd/l11 --live --case counter --provider both --max-calls 6

# 确认预算后再单独运行全套。两家合计最多 120 次请求，输出写到系统临时目录
go run ./cmd/l11 --live --case all --provider both --max-calls 60 --json > "$env:TEMP/af-l11-live.json"
```

`--max-calls` 必须等于 **每家调查题数 × 重复次数 × 6**，从单题切到全套需要重新确认。`--repeat` 支持 1 到 3。这个上限约束请求次数，无法保证账单金额。`known_tokens` 只累计有效用量，结合 `missing_usage` 和每次请求所属调查的输入、输出 Token 阅读。`duration_ns` 是调查耗时，包含取证和报告生成。结果文件只保留校验后的报告、评分和摘要，不包含模型原始回复或密钥。

先检查 `mode` 和 `complete`。如果 `complete=false`，检查 `interruption` 和各家已完成的试次，避免用不完整的两组分母做比较。遇到 429、网络、认证错误或超时会中止批次，不自动重试。正常响应中格式错误、漏报或错误引用按题计失败。退出码 0 表示通过，1 表示初始化或输出错误，2 表示参数错误，3 表示有调查未通过，4 表示批次中断，130 表示用户取消。`go run` 会在标准错误输出显示程序的非零退出码。

## 5. 验收与负对照

```powershell
go test -count=1 -v ./cmd/l11 ./internal/agent/providers/chat
go test -race -count=1 ./...
```

[协议测试](../../internal/agent/providers/chat/json_test.go) 检查参数隔离与失败用量。[命令测试](main_test.go) 校验每道题、消息一致性、脱敏、越权计划、重复键和预算。[配对测试](experiment_test.go) 注入两种规划策略，同一道题分别请求 4 次和 5 次，两边都可以通过。再将一侧的报告引用替换为不存在的 E999，两边宿主判断仍相同，但这侧报告被拒绝，配对结果出现差异。试着用断点跟随这条测试，从 `attempt` 走到 `Grade`，就能看到每一道校验如何影响最终得分。
