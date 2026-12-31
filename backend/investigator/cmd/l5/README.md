# L5 · 三条超时日志，足以认定连接池故障吗？

下一课 [L5.1 · 同一次排障如何委派给多个专家](supervisor.md) 复用本页的全部样本，增加 `--supervisor` 开关。

[L5.2 · 规划模型怎么选，循环委派怎么停](routing.md) 使用 `--routing auto` 和 `--routing cycle` 对照正常与异常的调用链。

先想象你在值班。商城用户反馈登录变慢，网关和 API 都报了 5 次 5xx，应用里还有 3 条数据库超时。你会先查什么？哪些新数据能改变你的判断？

本课保留 L3 的模型接口与证据账本，把“一次选一个工具”扩展成“一次规划一批独立检查，等结果齐了再决定下一批”。先用离线规划器跑通控制流。只读合成样本，无需密钥、数据库、Docker 或网络。

## 1. 先跑两次，只改一项观测

在 `backend/investigator` 目录执行。

```powershell
go run ./cmd/l5 --case pool demo/shop
go run ./cmd/l5 --case counter demo/shop
```

两个案例的前四份证据相同。时间固定在 2026-12-26 10:00 到 10:15 UTC，延迟和等待次数与前 15 分钟比较。

| 证据 | 读到的值 | 可以推到哪里 |
|---|---|---|
| E001 采样 | 3/3 个 API 实例、2/2 个网关有数据 | 本样本的成员覆盖完整，仍需检查请求量 |
| E002 总览 | API 有 5/200 次 5xx，网关也有 5/200 次。API P95 从 180 到 920 ms | API 错误率为 2.5%。同一请求经过两层，不能相加。还不知道登录是否受影响 |
| E003 登录路由 | 5/40 次 5xx，P95 从 200 到 1100 ms | 登录错误率为 12.5%，这批样本的 API 5xx 都在登录路由 |
| E004 错误分类 | 3 条数据库超时事件 | 有理由查数据库方向。日志条数与失败请求数没有一一对应关系 |
| E005 连接池 | `pool` 从 2 到 38 次，`counter` 从 2 到 2 次 | 前者支持连接池压力假设，后者削弱它。全服务指标不能指认某次请求 |

所以 `pool` 给出 `possible`，`counter` 给出 `weakened`。要进一步判断，拿同一请求的 trace 分开看获取连接、执行 SQL 和网络传输耗时。这个动作留给值班人，当前工具没有读取 trace 的能力。

## 2. Planning 如何把问题变成计划

**先明确下一条证据能区分哪些情况。** 如果连请求都没有，零错误说明不了恢复。如果登录主要返回 429，就先核对限流事件。一次只规划下一批能验证的动作，可以避免把“数据库慢”预先写进结论。

打开 [planning.go](../../internal/investigation/planning.go)，按 `planningFrame → plan → compile` 阅读。

1. Go 传入任务类型、已确认的短事实、上轮复核结果与剩余工具预算。模型拿不到场景名、应用名、原始日志和服务器凭据。
2. 规划器实现 `agent.LLMProvider`。课堂版 `OfflinePlanner` 用规则生成 JSON，能够选择合法步骤的子集和顺序。第一轮可能返回下面的提案。
3. `compile` 按宿主掌握的事实检查整批依赖、权限、重复项与预算，再生成调用 ID 和参数。模型既不能添加 `target`，也不能伪造 `E099` 或要求重启。一次提案中有一个非法步骤，整批不执行。

```json
{"hypothesis":"baseline","steps":["scrape_status","http_overview"]}
```

`hypothesis` 用有限的名字指代调查方向。`baseline` 检查数据是否足够，`route` 核对是否集中于登录，`pool` 验证连接池压力，`rate` 检查限流。`backup` 属于单独的备份任务。

## 3. 复杂任务如何编排

```text
登录问题
  ├─ scrape_status ─┐
  └─ http_overview ─┴─ 汇合与复核
                         ├─ 缺采样或无流量 → 说明缺口，停止
                         └─ route_breakdown
                              ├─ 无异常信号 → 说明窗口限制，停止
                              ├─ 429 → error_signals(rate_limit)
                              └─ 登录异常 → error_signals(timeout) 与 db_pool
                                              ↓
                                        汇合与复核
备份问题 → backup_freshness → 复核时效
```

图中的依赖是一张有向无环图。外层 `for` 循环允许根据新事实重新规划。已经取得证据的步骤不能再次申请，每轮至少消耗一个名额，所以循环有明确终点。

在 [workflow.go](../../internal/investigation/workflow.go) 找到 `Run`。它按顺序绑定目标、生成提案、验证整批、预扣预算、执行、登记、复核。留意三个地方。

- **为什么先预扣**　最后两个步骤都要占一个名额。并行分发前先检查整批，避免两个 goroutine 同时看到“还剩一个名额”。
- **为什么要等**　`executeBatch` 最多同时运行两个只读查询。每个 goroutine 写自己的结果槽。`WaitGroup.Wait` 返回后，只有协调器按提案顺序写账本。返回先后不会改变编号，L3 的串行 `Gate` 也没有被并发复用。
- **为什么再次绑定**　模型思考期间或工具读取期间，权限、清单版本或窗口都可能改变。复核不通过就停止，并撤下此前观测。普通工具失败则保留已验证的证据，报告 `incomplete`。

```powershell
go run ./cmd/l5 --case logs-down demo/shop
go run ./cmd/l5 --case logs-down --strategy staged demo/shop
go run ./cmd/l5 --case pool --strategy staged demo/shop
go run ./cmd/l5 --case pool --parallel 1 demo/shop
```

| 案例 | 策略 | 规划次数 | 工具申请 | 得失 |
|---|---|---:|---:|---|
| pool | batch | 3 | 5 | 最后一批可以并行 |
| pool | staged | 4 | 5 | 先看日志，多一次规划 |
| logs-down | batch | 3 | 5 | 也查了连接池，仍缺日志 |
| logs-down | staged | 3 | 4 | 知道缺日志后停下，少一次查询 |

`--parallel 1` 只改变已批准步骤的执行顺序。`--strategy staged` 改变规划时机，允许用日志结果决定还要不要查连接池。比较两种方式时，要同时考虑模型请求成本、工具压力和等待时间。

## 4. Reflection 如何检查自己的判断

在 [observations.go](../../internal/investigation/observations.go) 看 `accept`。例如全服务只有 5 次 5xx，登录路由报 6 次就说明数据不一致。通过数值和范围检查后，由 [ledger.go](../../internal/investigation/ledger.go) 生成本次运行的编号。每次调查从 E001 开始，编号仅在本报告内有效。

在 [reflection.go](../../internal/investigation/reflection.go) 看 `review`。本课用可单测的 Go 规则复核。每次回答三个问题。

1. 哪些是观察到的事实，哪些只是假设？`refs` 保留背景，`supports` 标注支持线索，`against` 标注反证，`gaps` 标注缺口。超时只是一条间接线索，不能靠投票定案。
2. 还有哪条低成本证据会改变结论？有就返回 `replan`，并把下一步和事实送回规划器。
3. 什么时候可以停止？`stop` 表示不再申请动作。`verdict` 描述调查结论，`stop_reason` 描述程序为何退出。日志缺失可以正常结束并给出 `inconclusive`，预算耗尽则返回 `limit` 和非零退出码。

```powershell
$r = go run ./cmd/l5 --case counter --json demo/shop | ConvertFrom-Json
$r.conclusion
$r.evidence | Where-Object { $_.evidence_id -in $r.conclusion.against } | ConvertTo-Json -Depth 8
go run ./cmd/l5 --budget 3 demo/shop
```

最后一条命令故意用完预算。此时只有采样、总览和路由三份证据，不能声称数据库已有异常。

## 5. 剩下的场景与测试

| `--case` | 预期行为 |
|---|---|
| `429` | 登录有 12/40 次 429，只补查限流事件，不调用 `db_pool` |
| `gap` | 采样只有 2/3 个实例，返回 `insufficient` |
| `idle` | API 无请求，返回 `no_traffic` |
| `quiet` | 有登录流量但窗口内没有所查异常，返回 `no_signal` |
| `backup` | 单独查备份时效，`demo/shop` 超期，`demo/blog` 在时效内。不能据此判断能否恢复 |

故障注入只针对 `demo/shop`。`demo/blog` 是共用网关的对照应用。数据来自 [合成数据源](../../internal/source/incident.go)，六个 [只读工具](../../internal/diagnostics/incident.go) 使用固定查询。日志只保留允许的分类计数。备份时效使用预先计算的样本状态。没有接生产监控、SSH、云端模型或自动修复。

```powershell
go test -count=1 -v ./cmd/l5 ./internal/diagnostics ./internal/investigation -run 'Test(Lesson|Incident|Workflow|RouteDenominator)'
go test -race -count=1 ./internal/investigation ./internal/diagnostics ./cmd/l5
```

先读 [表驱动场景与并发测试](../../internal/investigation/workflow_test.go)，再看 [反证、分母与应用隔离测试](../../internal/investigation/review_test.go)。第二条命令需要本机已配置支持 Go race 检测的 C 工具链。

本课把规划、执行与复核作为同一进程内的三个职责。执行器没有写工具，复核器只读已验证事实。将来替换规划模型时仍要保留 Go 的授权和预算检查。本例没有训练模型，也没有把复核文本写进长期记忆。

延伸阅读可从 [ReAct](https://arxiv.org/abs/2210.03629) 的行动与观测交替开始，再看 [Building effective agents](https://www.anthropic.com/engineering/building-effective-agents) 对并行与编排模式的讨论。[Reflexion](https://arxiv.org/abs/2303.11366) 进一步研究如何把文字反馈保留到后续尝试，与这里的单次调查复核有所区别。
