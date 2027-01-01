# 第 7/8 课（L10）· Eino、Google ADK 与 LangGraph 对照实验

假如登录接口出现 5xx，抓取覆盖、HTTP 总览都查过了，谁决定要不要继续查登录路由？下一步怎样拿到刚才选好的工具？一条旧的工具请求重放两次会发生什么？

先把一次排障分成三个动作，再对照三种框架保存状态、调度动作和调用工具的方式。沿用[第六课的 16 道题](../../internal/evals/cases.json)，没有增加真实模型、服务器或生产凭据。

## 1. 先画出一次排障

```text
                     ┌────── replan ──────┐
                     ▼                    │
开始 ────────────► plan ───► tools ───► review ── stop ──► 报告校验 ──► 评分
```

- `plan` 根据目标、已核验事实和剩余预算提出本轮检查。首轮基线使用规则，之后复用第五课的离线路由模型。宿主把计划编译为已经绑定目标和参数的只读工具调用。
- `tools` 通过框架的 `run_checks` 工具提交本轮检查清单。宿主预扣预算，同批最多执行两项独立检查。
- `review` 由宿主复算读数、登记证据、检查调查范围并给出 `replan` 或 `stop`。框架根据这个结果走条件分支。调查失败时提前终止，避免继续调用报告模型。

运行目录为 `backend/investigator`。当前工作区已装好隔离的 Python 环境，直接运行第二条即可。新检出项目时先用 [uv 和锁文件](https://docs.astral.sh/uv/concepts/projects/sync/) 准备依赖。

```powershell
uv sync --project cmd/l10 --locked --python 3.13
go run ./cmd/l10 --case counter
```

预期三条实现都走这三轮。

| 轮次 | 框架收到的工具名 | 宿主观察 | 复核结果 |
|---|---|---|---|
| 1 | scrape_status、http_overview | 采样齐全，API 有 5xx | replan |
| 2 | route_breakdown | 登录路由 40 次请求中 5 次 5xx | replan |
| 3 | error_signals、db_pool | 3 条数据库超时事件，连接池等待 2 → 2 | stop |

结论 `weakened` 表示全服务连接池压力上升的假设受到反证。切换到 `--case pool`，等待次数变成 2 → 38，结论变为 `possible`。再试 `--case gap`，采样存在缺口，第一轮就应该停下来。**图可以有循环，任务没有必要走完固定轮数。**

## 2. 状态、编排和工具分别由谁负责

| 对比项 | Eino · Go | Google ADK · Go | LangGraph · Python |
|---|---|---|---|
| 本课的基本单元 | 编译成可调用程序的 Graph | 自定义 Agent、Runner 与 Session | 编译后的 StateGraph |
| 状态放在哪里 | 每次 Invoke 创建的 graphState | 每次调查独立的 Session.State | 每次 invoke 传入的 TypedDict |
| 如何更新 | ProcessState 修改本次图状态 | 发出 Event，StateDelta 更新下一步 | 节点返回局部更新，由状态图合并 |
| 谁决定下一步 | 固定边与 NewGraphBranch | 自定义 Agent 写入下一步，Runner 再次调用时读取 | 固定边与 add_conditional_edges |
| 如何执行检查 | InferTool 与 InvokableRun | functiontool.New 与工具 Run | LangChain 的 @tool 与 invoke |
| 循环保护 | WithMaxRunSteps | 限制 Runner 调用次数 | recursion_limit |
| 本课的隔离方式 | 图共享，运行状态和工具闭包独立 | 每题重建内存会话服务 | 进程和图共享，每题新建状态并核对 run 编号 |

这张表描述本实验选择的实现。Eino 也有自己的 Agent 开发套件，Google ADK 支持其他编排方式，LangGraph 也能接入持久化。本课刻意限制变量，所有实现都只保留单次调查状态。

### 第一步，区分编排状态与业务状态

先读 [driver.go](../../internal/investigation/driver.go) 和 [workflow.go](../../internal/investigation/workflow.go) 中的 `RunDriven`。

```go
type Driver func(context.Context, Advance) error
type Advance func(Step) (Transition, error)

type Step struct {
    Node  string
    Round int
    Tools []string
}
```

`Driver` 可以决定什么时候调用 `Advance`。`Advance` 是宿主交给本次调查的一项有限能力。它只接受节点名、轮次和检查名称。举例说，第三轮的工具请求长这样。

```json
{"node":"tools","round":3,"tools":["error_signals","db_pool"]}
```

当前轮次、待办清单、继续或停止属于编排状态。目标、实例、采样窗口、日志过滤条件、预算、结果和证据账本属于业务状态，放在 Go 宿主。框架不用复制整个业务对象，也不能通过修改自己的状态获得其他工具的权限。

宿主先核对请求的轮次、顺序和工具清单，执行前再次核对授权范围。重复请求、替换工具、跳过复核、提前结束、结束后再次调用都不能通过。框架封装错误时，宿主仍保留原始停止原因。可以在 [driver_test.go](../../internal/investigation/driver_test.go) 里看这些反例。

### 第二步，Eino 的图如何工作

第一次用 Eino，可以先读 [Eino Cookbook](../../../../docs/eino-cookbook.md)，从空目录写一个查库存助手，再回来看图编排。

打开 [eino.go](eino.go)，先看 `newEino` 的末尾，再往回读节点定义。

```go
g := compose.NewGraph[packet, packet](
    compose.WithGenLocalState(func(context.Context) *graphState {
        return &graphState{}
    }),
)
```

Go 泛型指定图的输入输出类型。`packet` 随边传递本次回调、工具对象和复核结果。`graphState` 保留本次调用的轮次和待查工具。编译好的图可以多次调用，不同调查分别持有自己的状态。`ProcessState` 提供受保护的状态访问。本例三个节点串行推进，真正的并行工作在宿主批次内完成。

`plan → tools → review` 由普通边连接。复核节点后的 `NewGraphBranch` 根据 `decision` 选择 `plan` 或 `compose.END`。工具通过 `utils.InferTool` 从 Go 函数参数和结果类型推导契约，`InvokableRun` 消费 JSON 参数。参考 [Eino 图编排](https://www.cloudwego.io/docs/eino/core_modules/chain_and_graph_orchestration/chain_graph_introduction/)、[compose 状态 API](https://pkg.go.dev/github.com/cloudwego/eino/compose)和[工具适配 API](https://pkg.go.dev/github.com/cloudwego/eino/components/tool/utils)。

### 第三步，ADK 怎样把状态带到下一次调用

打开 [adk.go](adk.go)。这里让每次 Runner 调用完成一个节点，故意把相邻步骤隔开，方便观察状态是怎样传递的。

```go
event.Actions.StateDelta = map[string]any{"next": next}
yield(event, nil)
```

例如第一轮规划完成后，Agent 发出事件，`next` 是带着两个工具名的 `tools` 步骤。Runner 将事件写入会话。下一次调用通过 `ic.Session().State().Get("next")` 取出待办。`review` 决定进入下一轮或写入 `done`。同一份状态不需要再拼到自然语言提示词里。

本例使用自定义 Agent 和 `functiontool.New`。工具执行时创建 `agent.NewToolContext`，把工具请求与当前调用关联。这里不增加额外的 LLM 决策。每次调查创建独立内存会话服务，示例中的固定会话名只在这个范围内使用。若以后接共享持久服务，要改成真实的用户和任务分区，并明确保存和恢复结构体的编码方式。参见 [ADK 自定义 Agent](https://adk.dev/agents/custom-agents/)与[会话状态](https://adk.dev/sessions/state/)。

### 第四步，LangGraph 怎样合并节点的输出

打开 [agent.py](agent.py) 中的 `State` 和 `build_graph`。

```python
class State(TypedDict, total=False):
    run: int
    round: int
    tools: list[str]
    decision: str
```

规划节点只返回本轮要改变的字段。工具节点调用 `@tool` 包装的 `run_checks`，完成后清空工具清单。复核节点更新 `decision`，随后执行条件边。

```python
graph.add_conditional_edges(
    "review",
    lambda s: s["decision"],
    {"replan": "plan", "stop": END},
)
```

本例按顺序写入字段，默认更新会覆盖旧值。若将来把多位专家拆成并行节点并同时写同一个结果列表，需要明确合并规则，例如指定 reducer。若要跨进程恢复任务，可以用 checkpointer 并按 thread_id 区分任务。本课每次从空状态开始，未开启持久化。参见 [LangGraph Graph API](https://docs.langchain.com/oss/python/langgraph/graph-api)、[持久化](https://docs.langchain.com/oss/python/langgraph/persistence)和 [LangChain 工具接口](https://docs.langchain.com/oss/python/langchain/tools)。

### 第五步，工具在哪里运行

阅读 [tools.go](tools.go) 和 [langgraph.go](langgraph.go)。三个框架都有一个叫 `run_checks` 的批次工具。模型规划时选出的实际业务工具仍是 `http_overview`、`db_pool` 等六种只读检查。三轮排障可调用三次批次工具，实际发生五次检查，L9 的计数来自底层 Trace。把这两层相加会重复计数。

Go 版通过回调调用宿主。Python 版通过本机标准输入输出交换 JSON 行。Go 进程先给本轮任务一个序号，Python 只向 Go 请求 `plan`、`tools` 和 `review`，收到检查名、确认或继续决定。原始证据、目标和参考答案不会通过管道送入 Python。遇到错误只传 `abort`，Go 保留具体原因。

Python 进程每批启动一次，用独立解释器运行编入 Go 二进制的脚本，仍需要安装 LangGraph 依赖。通道串行复用，单行最多 4096 字节，检查序号、未知字段和节点类型。Go 上下文取消会结束阻塞的子进程。这里使用的是本地程序间的专用协议，未开放远程工具服务。使用自己信任的 Python 解释器，进程隔离不等于操作系统沙箱。

## 3. 复用第六课的评测集

```powershell
go run ./cmd/l10
go run ./cmd/l10 --runtime eino --case gap
go run ./cmd/l10 --runtime adk --case cycle
go run ./cmd/l10 --runtime langgraph --case pool
go run ./cmd/l10 --case counter --demo wrong-ref
```

最后一条故意把数据库超时事件的引用改为连接池读数。三个框架都应得到 `unsupported:db_timeout`。即使三者没有差异，任务仍然失败。这是区分「结果一致」与「结果正确」的简单办法。

[第六课](../l9/README.md) 里的 `adk` 对照研究是否使用专家委派。本课固定由 Go 宿主执行底层检查，比较三个框架如何调度整个调查循环。相同的运行时名字在这两课代表不同的实验条件。两课使用相同的离线模型、工具、逐题标签、报告校验和硬性评分器。本课关闭软评分裁判。

```powershell
$result = go run ./cmd/l10 --repeat 3 --json | ConvertFrom-Json
$result.runs | ForEach-Object {
    $_.runtime
    $_.summary
}
$result.differences
```

`--repeat` 接受 1 到 10。每个结果包含批次准备时间、汇总以及逐题记录。`steps` 列出实际经过宿主校验的节点和检查清单。`cancel` 在进入编排前就终止，因而没有步骤。对比逐题的停止原因、业务判断、评分、错误项和调用成本。忽略 Trace ID、时间以及并行检查完成顺序。独立检查和比较都通过才返回 0。

### 本机实测

Windows，Go 1.27.5，Eino v0.9.24，Google ADK Go v2.11.0，Python 3.13.12，LangGraph 1.3.6，langchain-core 1.9.8。使用编译后的 CLI 跑三轮，16 题 × 3 次 × 3 个框架，共 144 次调查，获得 144 个不同的 Trace ID。

| 框架 | 成功 | 事实准确率 | 必答覆盖率 | 工具 / 模型 | 已知 Token | 单次耗时中位数 |
|---|---:|---:|---:|---:|---:|---:|
| Eino | 48/48 | 51/51 | 51/51 | 147 / 108 | 21,240 | 0.997 ms |
| Google ADK | 48/48 | 51/51 | 51/51 | 147 / 108 | 21,240 | 1.275 ms |
| LangGraph | 48/48 | 51/51 | 51/51 | 147 / 108 | 21,240 | 8.352 ms |

每个框架的模拟费用已知小计为 $0.065760。模型离线题每轮缺失一次用量，不能当成完整账单。三个框架也都能检出 `omit`、`wrong-ref`、`overclaim` 三种负对照。

计时来自调查根 Span，包含本地模型、工具和报告生成。Eino 图的编译与 LangGraph 的 Python 启动另计，本机该批次分别约 0.53 ms 和 4.01 s。ADK 在每次调查中创建 Runner 与会话，开销包含在调查计时内。LangGraph 每个节点还含管道往返。本实验不包含真实模型网络等待，也没有随机化框架执行次序。实测值只描述这三种接法，不能据此给框架本身的性能排名。

## 4. 如何验证与继续学习

```powershell
cmd/l10/.venv/Scripts/python.exe -B -m unittest discover -s cmd/l10 -p 'test_agent.py'
go test -count=1 -v ./cmd/l10
go test -race -count=1 ./internal/investigation ./internal/evals ./cmd/l10
```

Linux 和 macOS 的默认解释器路径是 `cmd/l10/.venv/bin/python`。可以通过 `--python` 或环境变量 `AF_L10_PYTHON` 指定另一个已安装依赖的解释器。没有 Python 环境时可以单独运行两个 Go 框架。Go 测试在默认解释器不存在时会明确跳过跨语言集成测试，CLI 选择 LangGraph 或 all 时初始化失败会返回 1。CI 先安装锁定依赖并显式指定解释器。

- [Go 框架测试](go_test.go) 验证条件分支、工具参数、并发隔离和第六课全量用例。
- [Python 图测试](test_agent.py) 验证重新规划、终止、非法批次和循环上限。
- [进程通信测试](langgraph_test.go) 验证错序、额外字段、重复键、跨任务状态和取消。
- [完整对照测试](main_test.go) 验证逐题一致性、负对照、命令参数及输出脱敏。

编译后退出码 0 代表通过，1 代表初始化或输出失败，2 代表参数错误，3 代表任务失败或出现对照差异，130 代表用户取消。使用 `go run` 运行负对照会看到 `exit status 3`。

[第八课毕业项目](../l11/README.md)固定 Go 编排器、题目和预算，比较 DeepSeek 和 OpenAI。先看单题证据，再看重复成功率和实际用量。
