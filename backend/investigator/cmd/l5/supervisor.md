# L5.1 · 登录排障时，数据库专家需要知道多少？

在 `backend/investigator` 目录运行两次同一个案例。

```powershell
go run ./cmd/l5 --case counter demo/shop
go run ./cmd/l5 --supervisor --case counter demo/shop
```

两次都有 5 份证据。应用日志中出现 3 条数据库超时，连接池等待次数却从 2 到 2。第二条命令会多显示每份证据来自哪次委派。看完后，你应该能沿着 E005 解释谁拿到了数据、谁作了判断、谁有权把判断写进报告。

## 1. 哪些责任值得拆开

**多 Agent 协作**把任务交给有各自目标、上下文与能力的执行者。**Supervisor** 持有全局任务和停止条件。它分派有边界的子任务，收回结构化结果，决定继续、改查其他方向或结束。专家之间无需共享聊天记录。

这里的选择是“委派后返回”。如果把整段对话移交给数据库专家，由它继续和用户交谈，那是另一种协作方式，通常叫 handoff。排障时还要合并网关和应用两侧的证据，所以这里保留一个统一的汇报入口。

```mermaid
sequenceDiagram
    participant S as Supervisor
    participant M as 采样专家
    participant G as 网关专家
    participant A as 应用专家
    participant D as 数据库专家
    par 第一轮
        S->>M: 检查采样覆盖
        M-->>S: complete
    and
        S->>G: 判断 HTTP 趋势
        G-->>S: traffic
    end
    S->>G: 检查登录路由，带上已核验的 traffic
    G-->>S: degraded
    par 第三轮
        S->>A: 查询数据库超时事件
        A-->>S: timeout
    and
        S->>D: 比较连接池等待
        D-->>S: not_rising
    end
    S->>S: 复核 E004 与 E005，降低对连接池压力假设的信心
```

并行只是执行方式。即使加上 `--parallel 1`，每个专家仍有独立职责。反过来，L5 的单个规划器本来就可以并发读两个工具。

## 2. 三个框架怎么做

| 框架 | 委派和返回 | 控制上下文的方法 |
|---|---|---|
| Google ADK Go | [自定义 Agent](https://github.com/google/adk-go/blob/main/agent/agent.go) 可以自己写 Run。也能用 [agenttool.New](https://pkg.go.dev/google.golang.org/adk/v2/tool/agenttool) 把专家暴露为工具 | 本课由 Go 调用每次委派自己的 Runner，只装入任务所需字段 |
| Eino ADK | [supervisor.New](https://pkg.go.dev/github.com/cloudwego/eino/adk/prebuilt/supervisor) 接收主管与下属列表，子 Agent 通过主管协调 | 另一种 [AgentAsTool](https://www.cloudwego.io/zh/docs/eino/core_modules/eino_adk/agent_collaboration/) 方式默认传 request。显式启用 WithFullChatHistoryAsInput 才会传完整历史 |
| LangGraph / LangChain Python | 父图用节点和边表达路由，也可把专家包装成主 Agent 的工具 | 用[子图](https://docs.langchain.com/oss/python/langgraph/use-subgraphs)时，在节点里显式转换输入、输出，给每个子图保留自己的消息历史 |

用 Eino 预置模式时，核心装配大致如下。它解决角色之间怎么连接，权限仍由应用代码检查。

```go
team, err := supervisor.New(ctx, &supervisor.Config{
    Supervisor: lead,
    SubAgents:  []adk.Agent{gateway, application, database},
})
```

用 LangGraph 可以在父图的一个节点里手动裁剪状态。以下示意假设数据库子图已经定义好输入和输出。

```python
def call_database(state):
    result = database_graph.invoke({"task_id": state["task_id"], "objective": "waits"})
    return {"database_signal": result["signal"]}
```

如果看到旧教程里的 `create_supervisor`，可对照[官方迁移指南](https://docs.langchain.com/oss/python/migrate/langgraph-supervisor)。旧的独立包已不再积极维护，当前指南推荐主 Agent 调用工具封装的子 Agent。

本仓库已经在 L4 引入 Google ADK Go v2。继续使用这个依赖，可以把精力放在分工和证据上。Eino 和 LangGraph 仅作实现思路对照，本课没有引入这两套运行时。

## 3. 跟着 Go 代码走一遍

### 第一步　先定消息契约

读 [supervisor.go](../../internal/investigation/supervisor.go) 的 `Assignment`、`Finding` 和 `ReadProbe`。

```go
type Specialists interface {
    Investigate(context.Context, Assignment, ReadProbe) (Finding, error)
}
```

这三个入参解决三个不同的问题。Go 的 `context.Context` 传递取消和截止时间，`Assignment` 是专家要理解的任务，`ReadProbe` 是本次任务可以请求的一次只读查询。模型的对话历史和 Go 的 context 是两件不同的事。

网关第二次出场时能看到如下任务。示例把运行时随机生成的任务编号缩短了。

```json
{"task_id":"t3","role":"gateway","objective":"login","prior":"traffic"}
```

它返回一个可核验的判断。

```json
{"task_id":"t3","signal":"degraded"}
```

`prior` 是上次已验证的一项信号。改跑 `--case 429` 时，它变成 `rate`，网关专家就会申请查 429。数据库专家只收到 `waits` 任务，看不到用户聊天、网关历史或应用日志。

### 第二步　从已批准的计划分派任务

沿 [workflow.go](../../internal/investigation/workflow.go) 的 `Run → executeBatch`，再看 [supervisor.go](../../internal/investigation/supervisor.go) 的 `assign → delegate`。

| 角色 | 任务 | 可申请的查询 |
|---|---|---|
| monitor | 检查采样覆盖 | scrape_status |
| gateway | 判断 HTTP 趋势，随后单独核对登录路由 | http_overview 或 route_breakdown，每次只授权一个 |
| application | 查超时或限流分类 | error_signals，固定 kind 和上限 |
| database | 比较前后两个窗口的等待次数 | db_pool |
| backup | 检查备份时效 | backup_freshness，只用于独立备份任务 |

主管由原来的 Workflow 和本课的委派逻辑组成。L5 规划器仍提出检查计划，Go 先验证整批，再把已批准的检查转换为目标。专家选择查询名称和过滤条件，主管核对是否吻合。实际执行使用宿主绑定的参数，专家拿不到通用工具注册表。

`ReadProbe` 是闭包。每次委派有自己的一把锁，保护“是否已读”和“是否关闭”。并发抢同一份授权也只能读取一次。重复申请会让该回复失效。所有角色共享原有的五次工具申请上限，超时和失败都不会返还名额。

### 第三步　让专家在独立的 ADK 会话中工作

读 [specialists.go](../../internal/adkrun/specialists.go) 的 `Investigate`，然后看 `gateway`。

1. `agent.New` 创建具名的自定义 Agent。`runner.New` 配合 `session.InMemoryService()`，每份委派创建一个独立的短期会话。
2. ADK 把任务投递到 `InvocationContext.UserContent()`。网关专家根据 `prior` 选择查询分类，数据库专家只比较两次等待计数。
3. `workerView` 在宿主核对目标与时间范围，筛掉目标、实例名和无关字段。专家得到计算所需的数据。
4. 专家通过 ADK 事件返回 `Finding`。主管核对作者、任务编号和执行记录。会话随后丢弃，下次只显式带上必要信号。

这里用真实 ADK 运行时和本地规则模拟专家决策。每次委派没有额外调用云端模型。若日后接入多个 LLM，需将专家的请求与 token 统一计入总预算。进程内的会话隔离和受限回调也不等同于操作系统级的沙箱。

### 第四步　验收结果，再登记证据

看 [observations.go](../../internal/investigation/observations.go) 的 `accept` 和 [reflection.go](../../internal/investigation/reflection.go) 的 `review`。

宿主自己保存原始工具返回值。假设数据库专家拿到 `waits=2`、`previous_waits=2` 却报告 `rising`，宿主会重新计算并拒收。错误回复拿不到证据编号。有效的同批结果可以保留，报告标记为 `incomplete`。若权限或清单变化，已收集的观测和委派记录一并撤下。

两位专家的信号可以同时为真。`timeout` 支持调查数据库方向，`not_rising` 削弱“全服务连接池压力上升”的假设。主管需要说明证据能支持到哪一步，不能靠多数票确定根因。

## 4. 亲手验证

```powershell
go run ./cmd/l5 --supervisor --case 429 demo/shop
go run ./cmd/l5 --supervisor --case logs-down --strategy staged demo/shop
go run ./cmd/l5 --supervisor --case backup demo/blog
$r = go run ./cmd/l5 --supervisor --case counter --json demo/shop | ConvertFrom-Json
$r.rounds | ForEach-Object { $_.delegations } | Format-Table role,objective,prior,signal,evidence_id
$r.evidence | Where-Object { $_.evidence_id -in $r.conclusion.against } | ConvertTo-Json -Depth 8
```

第一条会走限流分支，第二条因为缺日志提前结束，两次都不调用数据库专家。第三条只委派备份专家。最后两条能从反证编号查到连接池原始等待次数。

```powershell
go test -count=1 -v ./internal/investigation ./cmd/l5 -run TestSupervisor
go test -race -count=1 ./internal/investigation ./cmd/l5 -run TestSupervisor
```

在 [supervisor_test.go](../../internal/investigation/supervisor_test.go) 里先看 `TestSupervisorMatchesSingleAgent`，它用八个场景比较证据、用量和结论。再看 `TestSupervisorRefusesBadWorker`，逐项对照越权、假结果和重复查询如何被拒绝。并发检测需要支持 Go race 的本机 C 工具链。

对简单且权限一致的查询，L5 的直接调用更省步骤。拆分专家的价值在于隔离上下文、限制可用能力、保留可核验的委派记录。这个实验没有显示多 Agent 能提高诊断准确率。
