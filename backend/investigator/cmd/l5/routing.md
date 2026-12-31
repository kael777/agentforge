# L5.2 · 规划模型怎么选，循环委派怎么停

这是后续八课的第一课。先用商城登录排障回答两个问题。什么检查值得花一次模型请求？如果数据库专家和应用专家反复要求对方判断，谁负责按下停止键？

在 `backend/investigator` 目录运行。所有输入都是本地样本，两个模型端点由 Go 函数模拟，无需 API Key。`--routing` 自动启用 [L5.1 的 ADK 专家](supervisor.md)，原来的 L5 和 L5.1 命令保留。

```powershell
go run ./cmd/l5 --routing auto demo/shop
go run ./cmd/l5 --routing cycle demo/shop
```

第二条故意演练失败，CLI 保留报告并以非零状态退出。请先看调用链的 C003 到 C005。

## 一、先分清三次选择

1. **选专家**。Supervisor 根据已有证据选择任务。登录 429 需要应用专家核对限流事件，登录 5xx 与延迟异常则优先排查数据库方向。
2. **选模型**。路由器为规划任务选择计算方式。两个模型都实现 `agent.LLMProvider`。固定的基础检查直接由 Go 选择。
3. **授予工具权限**。模型只能提出检查或委派。整批提案通过校验后，主管才给执行专家一次受限的读取机会。

| 输入 | 规划方式 | 为什么 |
|---|---|---|
| 采样与 HTTP 基线、备份时效 | Go 规则 | 查询范围固定 |
| 网关登录路由、应用错误分类 | lab-fast | 从有限的检查中选择 |
| 连接池等待和日志的交叉验证 | lab-reasoning | 根据日志是否已查、是否分步决定先查什么 |

这是按任务类型设计的教学策略。两个端点没有真实的价格、延迟或质量数据。是否值得使用推理模型，要用后续评测来回答。数值校验和最终证据复核一直由 Go 完成。

## 二、从一条正常调用链开始

```text
第 1 轮  C001  supervisor/baseline    Go 规则
第 2 轮  C002  gateway/login         lab-fast
第 3 轮  C003  database/waits        lab-reasoning
             └─ C004 application/timeouts   lab-fast
```

第三轮的数据库规划方可以提出以下 JSON。

```json
{"check":"db_pool","delegate":"application"}
```

应用规划方只收到本轮需要完成的目标，返回 `{"check":"error_signals"}`。宿主按固定顺序汇合为 `error_signals + db_pool`，再调用 L5 的 `compile` 做整批检查。两个实际查询可以并行。

**规划先后和证据编号是两件事。** C003 先请求协作，对应的连接池读数登记为 E005。C004 补查日志，对应 E004。`planned_by` 把执行记录连回规划记录。

```powershell
$r = go run ./cmd/l5 --routing auto --case counter --json demo/shop | ConvertFrom-Json
$r.chain.hops | Format-Table id,parent_id,round,depth,role,objective,tier,called,outcome
$r.rounds | ForEach-Object { $_.delegations } | Format-Table planned_by,role,objective,signal,evidence_id
$r.conclusion
```

`trace_id` 在每次运行时重新生成。`C001` 是本次调查的规划编号，`task_id` 标识一次执行委派，`E001` 是宿主核验过的一份证据。只有结合所属调查才可解释这些编号。

## 三、亲手制造循环

`--routing cycle` 让模拟的应用规划方把问题推回数据库。两位规划方都能拿出看似合理的理由，但它们还没有得到新的工具结果。

```text
C003 database/waits
 └─ C004 application/timeouts
     └─ C005 database/waits   called=false, outcome=cycle
```

如果按请求编号去重，C003 和 C005 永远不同。宿主用两个可比较的字符串构造 Go 的 map 键。

```go
type routeTask struct {
    Role      string
    Objective string
}
```

在当前架构中，一次规划只处理一个目标范围和一份固定证据快照，且每跳至多提出一个后继。只需在这条路径内检查 `角色 + 目标` 是否已经出现。用 `for` 循环推进，模型不能自行构造路径、修改深度或直接调用下一个 Agent。

- **同轮同目标**。C005 还未发出就被拒绝。第三轮所有工具提案丢弃，前两轮的 E001～E003 仍可供人工检查。五条记录中，一条使用 Go，一条被拦截，实际模型调用三次。
- **新证据允许重访**。运行 `go run ./cmd/l5 --routing auto --strategy staged demo/shop`。第三轮只查日志，第四轮带着新的证据重新进入 `database/waits`，这次允许查询连接池。
- **重复已完成的检查**。如果上轮已经查过日志，模型仍要求再委派同一任务，宿主在调用前返回 `no_progress`。
- **将来允许一跳分叉时**，要为每个分支维护自己的祖先路径。全局去重集合会误伤两个独立分支对同一专家的合法请求。全局预算仍应共享。

## 四、为什么有了环检测，还要其他限制

| 限制 | 解决的问题 | 失败信号 |
|---|---|---|
| 白名单和严格 JSON | 编造新角色、伪造深度、跨职责申请工具 | `route_denied` 或 `invalid_response` |
| 活跃路径查重 | 自己调用自己、两个角色互相委派 | `cycle` |
| 最大深度 | 角色不断变化而路径过长 | `depth_limit` |
| 跨轮模型预算 | 很多很短的调用链累计花费太大 | `model_limit` |
| 已有证据与工具预算 | 反复申请同一工具、申请过多检查 | `no_progress`、`invalid_response` 或 `limit` |
| 超时和取消 | 某一步等待太久或上层停止 | `deadline` 或 `cancelled` |

默认深度 3，允许配置 1～4，主管位于深度 0。`--model-budget` 默认 6，允许 1～6。`--budget` 仍按 L5 的约定设置工具上限，并令 `MaxTurns = budget + 1`，实际模型上限取两者较小值。调用前先扣次数，超时不退还、不自动重试，也不会偷偷换模型重试。超时通过 Go context 传递，要求适配器响应取消。

```powershell
go run ./cmd/l5 --routing auto --max-depth 1 demo/shop
go run ./cmd/l5 --routing auto --model-budget 2 demo/shop
```

以上两条都应以非零状态停止。两次拒绝的都是 C004，原因分别是路径太深和模型预算用尽。

每次转派前还要重新核对权限、清单版本和窗口。如果范围失效，宿主停止后续请求并撤下观测与轨迹。该课只讨论同一 Go 进程内的规划链，跨进程调用还需处理身份、消息可信度与共享预算。

## 五、按这五步读 Go 实现

1. [planning.go](../../internal/investigation/planning.go) 的 `Endpoint.request` 把模型名与适配器绑定，统一处理预算预扣、超时和响应校验。后续接真实模型时仍保留这层。
2. [routing_lab.go](../../internal/investigation/routing_lab.go) 的 `LabRouting` 注入两个独立的离线实现。对比正常和故障模式，找出应用规划方多返回的那个字段。
3. [routing.go](../../internal/investigation/routing.go) 的 `Routing.plan` 决定首个目标和端点，建立路径，检查预算，校验每次委派。`routeTask.authorize` 限定可申请的工具和下一跳。
4. [workflow.go](../../internal/investigation/workflow.go) 的 `Run` 在整条路径结束后编译并执行工具，按轮次与工具名关联 `planned_by`。执行专家继续使用真实 ADK Go 的短期会话与确定性规则。
5. [routing_test.go](../../internal/investigation/routing_test.go) 的 `TestRoutingBlocksBeforeDispatch` 同时检查错误原因、计费次数和实际数据源读取。只测程序最终返回错误，会漏掉“先执行后拒绝”的错误。

```powershell
go test -count=1 -v ./cmd/l5 ./internal/investigation -run TestRouting
go test -race -count=1 ./cmd/l5 ./internal/investigation -run TestRouting
```

第二条需要本机支持 Go race 检测的 C 工具链。下一课讨论 MCP 与 A2A，重点是工具调用和跨 Agent 协作分别需要什么协议。
