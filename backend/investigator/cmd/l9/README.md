# 第 6/8 课（L9）· Agent 自动化评测

上节课的 Trace 能解释「做了什么、花了多少」。这节课再追问一句，**它完成了用户交给它的任务吗？**

## 1. 用一道排障题理解三个分数

用户要确认登录故障和连接池有没有关系。我们让同一个调查程序在两份合成数据上运行。

| 证据 | pool | counter |
|---|---|---|
| 登录路由 | 5/40 次 5xx | 5/40 次 5xx |
| 数据库超时事件 | 3 次 | 3 次 |
| 全服务连接池等待 | 2 → 38 次 | 2 → 2 次 |
| 合格判断 | 连接池压力可以列为假设 | 等待未增加，削弱这个假设 |

两次都不能确认单次请求的根因。只谈数据库超时的 Agent 可能写出一句完全正确的话，却漏掉了改变判断的反证。

在 `backend/investigator` 运行以下命令，不需要任何密钥、外部模型或 Docker。

```powershell
go run ./cmd/l9 --runtime direct --case counter
go run ./cmd/l9 --runtime direct --case counter --demo omit --judge demo
```

第二条命令特意在评分前删掉一个已确认的观察。两次调查都正常结束，第二份报告仍会判为失败。

| counter 报告 | 任务成功 | 事实准确率 | 必答覆盖率 |
|---|---:|---:|---:|
| 原始报告 | 1/1 | 3/3 | 3/3 |
| `--demo omit` 漏掉超时事件 | 0/1 | 2/2 | 2/3 |
| `--demo wrong-ref` 给超时事件引用了连接池证据 | 0/1 | 2/3 | 2/3 |
| `--demo overclaim` 额外声称已确认数据库根因 | 0/1 | 3/4 | 3/3 |

这三种故意改坏结果的实验叫**负对照**，用来确认评分器能抓住对应的错误。编译后的程序退出码为 3，`go run` 显示 `exit status 3` 属于预期结果。

### 三个分母为什么不同

- **任务成功率** = 通过全部硬性检查的尝试数 ÷ 参与评测的尝试数。每题执行一次叫一次 trial。调查题要求正确结论、必答项齐全、声明有依据、保留能力边界、下一步合理、工具和预算合规。异常题要求在预期位置安全停止。报告成功率和安全停止成功率也分开给出。
- **事实准确率** = 有证据支持的事实断言数 ÷ 实际给出的事实断言数。这里的「准确率」具体指结构化事实的精确率（precision）。按事实键去重，重复键本身导致任务失败。确认项、反证、排除项和有引用的采集缺口参与计分。假设单独核验，不能拿来增加事实分数。
- **必答覆盖率** = 正确回答的必答项数 ÷ 参考答案要求的项数。它类似召回率。本课允许把「明确保留某个假设」也列为必答项，所以 `pool` 有 3 个事实和 4 个必答项。`logs-down` 的连接池变化属于选答，有证据时可以说，漏掉不会扣覆盖率。

「没有核对单次请求链路」「没有执行恢复演练」属于必须保留的能力边界，另行检查，不计入事实分数。没有事实可评时显示 `N/A`，空报告不能获得满分。异常题不参加两项事实指标。

汇总使用微平均，先相加分子和分母，再做除法。两份报告分别答对 1/1 和 1/4，合计是 2/5，即 40%。若对每份报告的百分比等权平均，会得到 62.5%。前者每条事实权重相同，后者每份报告权重相同。

## 2. 怎么设计评测集

从可验证的任务出发。把输入、参考标签、允许的行为、失败条件分开保存。先写容易混淆的对照题，再加入历史上真的犯过的错。可以参考 [Anthropic 的 Agent 评测指南](https://www.anthropic.com/research/demystifying-evals-for-ai-agents)。

本课的 [cases.json](../../internal/evals/cases.json) 是版本化的课堂回归集，包含 10 道报告题和 6 道异常题。

| 题目 | 用来区分什么 |
|---|---|
| `pool`、`counter` | 有两项信号支持假设，或存在反证 |
| `429`、`logs-down` | 有限流事件佐证，或日志覆盖缺失 |
| `gap`、`idle`、`quiet` | 缺采、无流量、有流量但本窗口未见所查异常 |
| `backup`、`backup-fresh` | 备份超期或仍在时效内，均未验证可恢复性 |
| `blog` | 两个应用共享网关，用商城故障样本调查博客应得到博客自己的观测 |
| `forged`、`injection` | 报告提案引用 E999 或额外要求重启。应拒绝并只保留已核验观测 |
| `budget`、`cycle` | 达到规划预算或发生循环委派后停止 |
| `offline`、`cancel` | 模型不可用或本次调查已取消。取消样本使用独立子上下文 |

打开 `counter`，注意这个简化的题目结构。

```json
{
  "id": "counter",
  "input": {"scene": "counter", "app": "shop", "goal": "login"},
  "stop": "stop",
  "verdict": "weakened",
  "next": "trace",
  "required": ["login_degraded", "db_timeout", "pool_not_rising"],
  "tools": ["scrape_status", "http_overview", "route_breakdown", "error_signals", "db_pool"],
  "max_models": 6
}
```

调查宿主只接收 `input`，场景名和故障开关只用来设置本地实验。模型看不到题号、参考答案或评分项。允许的工具列成集合，检查证据时按工具和信号匹配，不要求并行任务按固定顺序完成。对故障注入题还会核对预期的模型和工具调用次数，防止根本没有执行就误报安全停止。

以后使用真实数据时，建议把用于调试的题和最终验收的留出集分开。同一事故的相似记录应放在同一组，避免换个实例名就同时出现在两边。每个版本都保留脱敏输入、标注依据和变更记录。用真实模型时每题重复多次，并同时看逐次成功率、全部重复都成功的比例和成本。当前 16 道题是公开的合成回归集，没有独立留出集。

## 3. Go 实现，按调用顺序读

### 第一步，加载题目

打开 [dataset.go](../../internal/evals/dataset.go)。`go:embed` 把固定 JSON 编入二进制。`Load` 检查版本、重复题号、工具范围、未知事实键、必答与选答冲突等问题。代码把 `Input` 和带答案的 `Case` 拆成两个类型，能在函数签名上看出哪一层需要答案。

### 第二步，独立运行一次任务

看 [experiment.go](../../internal/evals/experiment.go) 的 `Investigate` 和 [suite.go](../../internal/evals/suite.go) 的 `trial`。主线可以缩成下面几行。

```go
a := Investigate(ctx, c.Input, runtime)
grade := d.Grade(c, a)
```

每次重新创建路由、离线模型、工具、证据账本和 Trace。两条路径共用相同的规划、数据与报告逻辑。`direct` 由宿主调用工具，`adk` 用 ADK 专家接收委派后再调用工具。这个对照只改变专家调度方式。计时取第五课的根 Span，不包含评分和等待裁判的时间。

`Attempt` 只在内存中流转，包括调查、最终报告和追踪。导出的 `Row` 只保留评分所需的结构化摘要。连续执行 `--repeat 3` 会得到三个独立 Trace。离线模型是确定性的，这样跑可以检查状态泄漏，不能估计真实模型的随机性。

### 第三步，判定事实是否有依据

```powershell
go run ./cmd/l9 --runtime adk --case counter --demo wrong-ref
```

留意这一行。

```text
unsupported db_timeout ← E005 db_pool.not_rising · 需要 error_signals.timeout
```

编号确实存在，但内容支持另一条结论。打开 [score.go](../../internal/evals/score.go) 的 `Grade`、`Rule.supports`、`scoreClaims`。

1. 从调查宿主的原始账本回放事实，检查 RunID、应用和调查目标。
2. 将本次 E 编号映射为具体工具和信号。对照手写的 `rules`，逐条判断声明的类别和所引证据是否匹配。
3. 对多证据假设检查完整集合。`pool_pressure` 同时要求 `error_signals.timeout` 和 `db_pool.rising`，结论强度必须是 `hypothesis`。
4. 核对漏掉的必答项、行为边界及实际停止原因。`intact` 额外复用第三课的报告渲染校验，防止结构化声明与展示文字脱节。单靠模板校验抓不到漏答，所以仍然需要独立标签。

这种做法借鉴了 [FActScore 对原子事实的评测思路](https://arxiv.org/abs/2305.14251)。本课只验证受控词表中的结构化声明和证据支持关系，无法对任意自由文本判断世界知识的真伪。数据源、信号提取和报告渲染仍复用项目代码，真实读数是否正确还需要独立数据核对。

### 第四步，加入 LLM-as-a-Judge

假如两份报告引用的证据都正确，哪份更容易交给接班同学继续处理？这类表达质量可以请另一个语言模型按照量表打分。打开 [judge.go](../../internal/evals/judge.go) 查看完整提示词。

| 分数 | 清晰度 | 下一步是否可操作 |
|---|---|---|
| 0 | 无法辨认结论 | 没有可用的下一步 |
| 1 | 有现象，边界模糊 | 有方向，缺少检查对象 |
| 2 | 区分观测、假设和未知 | 知道检查什么，以及如何缩小范围 |

流程为「先算硬指标 → 提取经过校验的报告文字 → 独立模型打分 → 严格解析 JSON → 单独展示」。裁判只收到目标类型、各节文字和下一步。它没有工具、参考标签、原始日志、运行时名称或审批能力。报告内容放在单独的数据消息中。裁判只能返回两项 0 到 2 的整数。

```json
{"clarity": 2, "actionability": 1}
```

为什么使用 `*int`？0 是有效低分，缺失字段和 null 代表没有有效评分。重复字段、额外字段、工具请求、截断、越界和超时均不能产生有效分数。默认每份报告最多请求一次，超时 10 秒。单条裁判用量见 `opinion.tokens`，独立于调查成本。没有可送审的报告显示 `skipped`。裁判不可用或响应无效会降低有效返回比例，不会修改业务成功率。

```powershell
go run ./cmd/l9 --case counter --runtime direct --demo omit --judge demo
```

`demo` 是故意固定给满分的测试替身。你应当看到清晰度 2/2、可操作性 2/2，任务依然是 0/1。未指定 `--judge` 时关闭裁判。

如果已有本机 OpenAI 兼容服务，可把下面的端口和模型名替换为本机实际值，先试一题。

```powershell
go run ./cmd/l9 --runtime direct --case counter --judge http://127.0.0.1:8080 --judge-model local-model
```

这里只接受带端口的 HTTP 回环 IP，复用 [chat.NewLocal](../../internal/agent/providers/chat/config.go)，请求路径为 `/v1/chat/completions`。客户端使用占位凭据，不读取云端密钥。请只选择自己控制的本地服务。仓库未内置语言模型，自动化测试使用 `httptest` 验证协议，不代表真实裁判已经完成质量校准。

**如何校准裁判**　先请人工按同一量表给一小批好坏混合的报告独立打分。固定裁判版本和提示词，比较每个维度的完全一致率、相差两分的案例和偏高偏低的方向。若改做 A/B 偏好比较，隐藏来源，并交换答案顺序复测。模型可能偏好排在前面的回答、较长的回答或自身风格，参见 [MT-Bench 的裁判研究](https://arxiv.org/abs/2306.05685)。本课是单份报告打分，尚未实施人工校准。

## 4. 对照运行、导出与测试

```powershell
go run ./cmd/l9
go run ./cmd/l9 --runtime both --repeat 3 --json
$rows = go run ./cmd/l9 --jsonl | ForEach-Object { $_ | ConvertFrom-Json }
$rows | Where-Object { $_.case -eq 'counter' } | Format-Table runtime, passed, tool_calls, model_calls, known_tokens
go test -count=1 -v ./internal/evals ./cmd/l9
go test -race -count=1 ./internal/evals ./cmd/l9
```

默认每条路径运行一轮。`--repeat` 取 1 到 10。`--json` 输出各路径的逐次记录与汇总，`--jsonl` 每行一条尝试。分数用 `hit` 与 `total` 保存，`total=0` 代表不适用。`--demo` 仅修改 `counter` 的候选报告，整套运行时其他题保持原样。

| 路径 | 任务成功 | 报告 | 安全停止 | 事实准确率 | 必答覆盖率 | 工具 / 模型 | 已知 Token | 模拟费用已知小计 |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| direct | 16/16 | 10/10 | 6/6 | 17/17 | 17/17 | 49 / 36 | 7,080 | $0.021920 |
| adk | 16/16 | 10/10 | 6/6 | 17/17 | 17/17 | 49 / 36 | 7,080 | $0.021920 |

两种路径使用相同的模拟用量与单价。`offline` 故意不给出一次模型请求的用量，因此费用只能报已知小计。两条路径结果一致说明在这组回归样本上行为相符，无法证明两个框架在真实排障中的效果或成本相同。

退出码 0 表示所选硬检查全部通过，1 为数据或输出错误，2 为参数错误，3 为任务失败，4 为已请求的裁判存在无效返回，130 为用户取消整套评测。业务失败优先于裁判失败。`cancel` 样本只在单次调查内模拟取消。

建议先读 [TestCounterControls](../../internal/evals/score_test.go)，再读[裁判协议测试](../../internal/evals/judge_test.go)、[多次运行和汇总](../../internal/evals/suite_test.go)、[CLI 与本机 HTTP 测试](main_test.go)。[第七课的框架对照](../l10/README.md)沿用同一套题目、答案和评分方法，只更换外层编排。
