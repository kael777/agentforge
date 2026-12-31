# 第 5/8 课（L8）· 追踪多 Agent 调查与计算 Token 成本

一次登录故障调查用了 5 次专家检查、4 次模型请求。运维同学问「这次为什么慢」，财务同学问「哪个模型最贵」。先猜一下，这两个人要看的会是同一行吗？

本课在本机跑真实的 Go 编排、ADK 专家、工具分发和 OpenTelemetry SDK。数据、模型响应、用量和单价都是课堂样本。命令固定使用 `demo/shop`，不需要密钥、Docker、Collector 或远端主机。在 `backend/investigator` 下运行以下命令。

## 1. 先分清三种信号

| 信号 | 可以回答的问题 | AgentForge 示例 |
|---|---|---|
| Log 日志 | 某个时刻发生了什么 | 复检拒绝，原因是 `below_min_ready` |
| Metric 指标 | 一批任务整体怎样 | 过去一小时的成功率、延迟 P95、各模型的 Token 总量 |
| Trace 追踪 | 某一次任务经历了哪些步骤 | 谁委派了数据库专家，哪个工具超时，哪次重试产生了用量 |

[OpenTelemetry](https://opentelemetry.io/docs/what-is-opentelemetry/) 提供统一的 API、SDK 和传输机制。可以把一次操作标记为一个 **Span**，程序在操作开始和结束时告诉 SDK 发生了什么。SDK 根据采样策略收集 Span，交给处理器，再由导出器把记录送到目的地。存储、检索和仪表盘可以独立选择。

本课集中实现 Tracing。CLI 还会从本次 Trace 算出费用和最慢工具，方便当场验证。跨任务的指标、日志采集、远程上报都没开启。若以后只采样 10% 的 Trace，单靠这些样本无法对全量账单做精确对账，应在每次模型请求处独立记录用量。

## 2. 先读一棵树

```powershell
go run ./cmd/l8 --case counter
```

在输出里找以下片段。这里省略了前两轮、ID 和时间。并行检查的打印顺序可能不同。

```text
investigate
  supervisor
    plan database C003
      model lab-reasoning
      plan application C004
        model lab-fast
    specialist database ← C003
      tool db_pool
    specialist application ← C004
      tool error_signals
  report
    model lab-writer
```

- **Trace ID** 把同一次调查的操作串在一起。重新发起调查会分配新 ID，离线回放保留原 ID。
- **Span ID** 区分一次具体操作。即使同一个模型连续请求两次，也有两个 Span ID。
- **Parent ID** 表示直接父操作。树的缩进来自这个字段。例如数据库规划将一项规划工作交给应用规划，C004 嵌套在 C003 下。
- **Span Link** 表示另一条因果关联。执行检查时规划已经结束。两个专家都由 Supervisor 调度，可以并行工作。箭头指向先前的计划，回答「为什么做这件事」。详见 [OpenTelemetry 的 Trace 与 Span Link](https://opentelemetry.io/docs/concepts/signals/traces/)。

`C003` 是本次调查中的规划编号，`E005` 是证据编号。二者都不能充当跨调查的 Trace ID。初始规则规划 C001 可以产生两项检查，却一次模型也没有调用。默认案例一共 21 个 Span，其中仅 4 个是模型请求。

**读耗时时先看根节点。** 假设两个同一时刻启动的工具分别跑了 80 ms 和 120 ms，等待两者完成约需 120 ms。把 200 ms 当成用户等待时间会重复计算重叠区间，把父 Span 再加进去还会多算一遍。最慢工具是排查线索，端到端用时看 `investigate`。本机极短的操作偶尔显示为 0s，与时钟分辨率有关。

## 3. 顺着 Go 代码走一遍

### 第一步，给每次调查建立独立的追踪上下文

打开 [main.go](main.go)，找到这三行。

```go
ctx, run := telemetry.Begin(ctx)
outcome := lesson(ctx, *scene, *review, in, terminal)
view := run.Finish(outcome)
```

[Begin](../../internal/telemetry/trace.go) 创建当前调查专用的 `TracerProvider`，拿到 `Tracer` 后启动根 Span。课堂全量采样，使用同步的本地导出器，不改全局 Provider。`Finish` 在子任务都返回后关闭根 Span、汇总用量。原有命令没有调用 `Begin` 时，追踪包装器直接跳过采集。

### 第二步，让子操作继承正确的父节点

[Go 插桩](https://opentelemetry.io/docs/languages/go/instrumentation/) 的关键是 `tracer.Start` 同时返回新上下文和 Span。下面是简化的写法。

```go
func check(ctx context.Context) (err error) {
    ctx, span := telemetry.Start(ctx, "tool", "db_pool")
    defer func() { span.End(telemetry.Outcome(err)) }()
    return readPool(ctx)
}
```

把返回的 `ctx` 继续传给下游，SDK 才能看见当前 Span。`defer` 中用闭包读取最终错误，直接在注册 `defer` 时计算 `Outcome(err)` 会过早读到 nil。若中途换成 `context.Background()`，上游的追踪信息、超时和取消信号都会丢失。

依次打开 [workflow.go](../../internal/investigation/workflow.go) 的 `executeBatch`、[supervisor.go](../../internal/investigation/supervisor.go) 的 `delegate` 和 [gate.go](../../internal/investigation/gate.go) 的 `executeRegistry`。各 goroutine 从同一个 Supervisor 上下文派生自己的检查上下文。专家传下来的上下文使工具成为该专家的子节点。手写循环也复用这个工具入口，命中缓存和提前拒绝都不会多算工具执行。

### 第三步，把已经结束的规划与后续执行关联

在 [routing.go](../../internal/investigation/routing.go) 里，委派下一跳时使用最新的 `ctx`，各层规划在返回时依次结束。[Plan 和 Expert](../../internal/telemetry/trace.go) 分别负责保存和查找本次调查的 `hop → SpanContext`。专家启动时用 `trace.WithLinks` 附加规划来源，父上下文仍由实际调度者提供。不同调查可以各有一个 C003，互相不会串线。

当前实现覆盖单进程内的多 Agent。若将来把专家拆成远端 A2A 服务，Go 变量无法直接跨进程。客户端需要向请求头注入上下文，服务端提取后再创建 Span，例如使用 W3C `traceparent`。传过来的追踪 ID 只用于关联，授权仍须独立校验。参见 [上下文传播](https://opentelemetry.io/docs/concepts/context-propagation/)。

### 第四步，在真实的模型调用入口记账

打开 [cost.go](../../internal/telemetry/cost.go) 的 `Complete`，再看 [lesson.go](lesson.go) 里提供模拟用量的 [fake.WithUsage](../../internal/agent/providers/fake/usage.go)。一次 `provider.Complete` 对应一个模型 Span。先读取本次响应可用的 usage，再记录结果状态。汇总只遍历 `operation == "model"` 的记录。若再把 Supervisor 和专家的用量小计相加，同一笔请求就会重复入账。

## 4. 手算一次费用

下面均为**虚构课堂单价**。输入与输出各自按每百万 Token 的美元单价计费。用整数微美元保存结果，最后显示美元。这里每 1 美元等于 1,000,000 微美元，恰好抵消了单价分母。

```text
费用（微美元）= 输入 Token × 输入单价 + 输出 Token × 输出单价
```

| 模型 | 请求数 | 总输入 | 总输出 | 输入 / 输出单价 | 微美元 |
|---|---:|---:|---:|---:|---:|
| lab-fast | 2 | 200 | 40 | 1 / 3 | 320 |
| lab-reasoning | 1 | 300 | 60 | 4 / 12 | 1,920 |
| lab-writer | 1 | 200 | 40 | 2 / 6 | 640 |
| 合计 | 4 | 700 | 140 | | 2,880 |

本次是 **840 Token，模拟费用 $0.002880**。推理模型只调用一次，却占费用的三分之二。若要优化，先检查这次调用是否改善了排障结果。[第六课](../l9/README.md) 在同一批样本上记录任务成功率、事实准确率、延迟和成本。

再分别运行下面两次。

```powershell
go run ./cmd/l8 --case retry
go run ./cmd/l8 --case unknown --json
```

- `retry` 单独运行 L3 循环。第一次超时仍回报 400 输入和 100 输出，第二次成功回报 800 输入和 200 输出。合计 2 次尝试、1 次失败、1 次重试、1,500 Token、$0.002100。请求数已含重试。
- `unknown` 让报告模型不回传用量。4 次调用只有 3 次可计价。`missing_usage=1`、`complete=false`，600 Token 和 $0.002240 都是已知小计。即使报告成功，也不能把缺失的费用记成免费。
- 如果仅收到总 Token 数，保留该总量。没有输入输出拆分或没有适用单价时，`unpriced` 增加。真实结算还需处理供应商定价版本、缓存计价、折扣和账单核对。当前样本未模拟这些规则，也未发出付费请求。

## 5. 用 Trace 排查异常与审批

```powershell
go run ./cmd/l8 --case tool-timeout
go run ./cmd/l8 --case cycle
go run ./cmd/l8 --case counter --review drift
```

1. `tool-timeout` 给本地连接池查询设置 10 ms 超时。沿 `supervisor → specialist database → tool db_pool` 查找 `deadline`。调查提前停止，报告模型未调用。
2. `cycle` 中 C005 被循环检测阻止。检查记录里有 5 次规划，模型请求仅 3 次。被拒绝的委派没有产生额外模型用量。
3. `--review drift` 显式附加[第四课的本地审批](../l7/README.md)。核对终端信息后，按提示输入完整的 `approve <当次 ID>`。`approval` 包含等待人的时间，`preflight` 只包含复检及模拟判断。复检发现剩余副本不足，记录 `below_min_ready`。换成 `--review ok` 可以看到 `dry_run_only`。也可以输入 `reject` 直接拒绝。

仅 `counter` 和 `pool` 支持附加审批。调查不会自动发起变更，审批练习不会执行重启。上述拦截场景的程序退出码为 3，`go run` 会打印 `exit status 3`。成功运行或成功回放返回 0，文件错误返回 1，命令用法错误返回 2，中断返回 130。运行 `go run ./cmd/l8 --help` 可以查看全部样本。

## 6. 保存、回放与验证

```powershell
$traceFile = Join-Path $env:TEMP ("af-trace-" + [guid]::NewGuid().ToString() + ".json")
go run ./cmd/l8 --case counter --save $traceFile
go run ./cmd/l8 replay $traceFile
(Get-Content -Raw $traceFile | ConvertFrom-Json).totals
```

`--save` 只新建文件，`--json` 可直接输出同一份课堂快照。导出器按[固定字段和标签](../../internal/telemetry/labels.go)提取耗时、关系、结果码和已知用量，不写入原始提示词、消息、参数、证据内容、凭据、主机地址、审批 ID 或异常正文。审批提示单独输出到终端。

[回放](../../internal/telemetry/replay.go) 检查版本、大小、父子关系、时间范围、规划关联和课堂单价，再重新计算用量与费用。上限为 1 MiB、256 个 Span。回放不会重新访问模型、工具或审批服务。这里用的是项目自己的精简 JSON 格式，无法直接导入 OTLP 接收端。校验只能发现结构或小计不一致，不能证明文件来源，也不能替代审计记录。

```powershell
go test -count=1 ./cmd/l8 ./internal/telemetry ./internal/investigation
go test -race -count=1 ./cmd/l8 ./internal/telemetry ./internal/investigation
```

建议依次读[委派与并行测试](../../internal/investigation/telemetry_test.go)、[计费与并发隔离测试](../../internal/telemetry/trace_test.go)、[回放校验测试](../../internal/telemetry/replay_test.go)和[端到端命令测试](main_test.go)。测试断言父子关系、停止原因和用量，避开随机 ID、绝对耗时和 goroutine 完成顺序。
