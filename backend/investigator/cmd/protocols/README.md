# 第 2/8 课 · 用 MCP 查询工具，用 A2A 委派排障

假设商城登录突然变慢。你既可以请 AgentForge 给出连接池等待次数，也可以把整次排障交给它。前一种情况下，调用方决定查什么、如何解读。后一种情况下，接收任务的 Agent 自己选择检查步骤，交付有证据的报告。

在 `backend/investigator` 运行。程序使用合成样本，不需要 API Key、SSH、生产监控、Docker 或外部模型。

```powershell
go run ./cmd/protocols demo --case counter demo/shop
```

留意五个输出标记。`tools/list` 列出工具，`Agent Card` 列出对外能力，`SendMessage` 给你任务编号，`GetTask` 获取状态，`Artifact` 是结果。登录路由出现 5/40 次 5xx，应用有 3 条数据库超时，连接池等待却从 2 次到 2 次。因此连接池压力上升的假设被削弱。

## 1. 先画清楚两条边界

| 对比 | MCP · Model Context Protocol | A2A · Agent2Agent |
|---|---|---|
| 本课的请求 | `db_pool({})` | 请完成 `login` 排障 |
| 如何知道对方能做什么 | `tools/list` 给出名称、说明和参数 Schema | Agent Card 描述技能、端点和协议 |
| 谁规划具体步骤 | 使用工具的宿主 | 接收任务的 Agent |
| 本课的响应 | 结构化读数与可读文本 | 任务状态、证据摘要和调查结论 |
| 本课的传输 | JSON-RPC，通过子进程标准输入输出 | A2A 1.0 JSON-RPC，通过本机 HTTP |

选择依据是交付责任。MCP 还支持资源、提示词等能力，A2A 也可以直接返回一条消息。耗时长短不能单独决定用哪种协议。参阅 [MCP 架构](https://modelcontextprotocol.io/docs/learn/architecture)、[A2A 与 MCP 的关系](https://a2a-protocol.org/latest/topics/a2a-and-mcp/)。

```mermaid
sequenceDiagram
    participant C as 调用方
    participant S as AgentForge A2A 服务
    participant W as Supervisor 与 ADK 专家
    participant M as MCP 工具子进程
    W->>M: tools/list
    M-->>W: 六个工具与参数约定
    C->>S: GET /.well-known/agent-card.json
    S-->>C: login、backup
    C->>S: SendMessage(login, returnImmediately=true)
    S-->>C: task ID 和 context ID
    S->>W: 调查已绑定应用
    loop 仅执行计划批准的查询
        W->>M: tools/call
        M-->>W: structuredContent
    end
    W-->>S: 宿主核验过的调查结果
    C->>S: GetTask(task ID)
    S-->>C: 完成状态与 Artifact
```

实际轮询可在调查期间开始。示意图只画了最后一次查询。`demo` 把 A2A 客户端和服务放在同一个进程，确实经过回环 HTTP。MCP Server 在另一个进程，使用真实的 stdio 通信。

## 2. 用 Go 实现 MCP Server

打开 [mcp.go](../../internal/protocols/mcp.go) 的 `NewToolServer`。宿主在启动时用清单绑定 `demo/shop` 或 `demo/blog` 和固定 15 分钟窗口。服务端复用 [已有六个工具](../../internal/diagnostics/incident.go)，逐个把 Definition 映射为 `mcp.Tool`。

- **Host** 是运行整个排障流程的程序，管理权限、预算和连接。
- **Client** 在本课中由 `OpenTools` 建立，负责发现与调用。
- **Server** 由 `mcp` 子命令启动，负责验证参数和执行受限读取。

核心是复用原始 `json.RawMessage`。如果先把参数解码成 map，重复键可能已经丢失。`server.AddTool` 的低层处理器把原参数交给注册表，继续拒绝越权的 target、重复键和超出上限的 limit。`ReadOnlyHint` 只是声明，真正的约束在 Go 服务端。

下面是一条省略了版本元数据的教学请求。`id` 用于把本次请求和响应配对。

```json
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"db_pool","arguments":{}}}
```

成功时读取 `structuredContent`。工具返回 `isError=true` 不能视作零次等待。MCP 的协议版本会影响连接初始化。让 SDK 处理现代版本的发现和旧版的 `initialize` 握手，避免把某一种握手写成所有客户端的固定步骤。参阅 [MCP 工具规范](https://modelcontextprotocol.io/specification/2026-07-28/server/tools) 和 [生命周期规范](https://modelcontextprotocol.io/specification/2026-07-28/basic/lifecycle)。

## 3. 把 MCP Client 接到已有工作流

打开 [main.go](main.go)，按 `run → OpenTools → workflow.Run` 阅读。`mcp.CommandTransport` 启动当前程序自己的 `mcp` 子命令。`session.Tools` 支持分页枚举，连接时读取一次本次工具清单。`Tools.Execute` 通过 `session.CallTool` 发送查询，再映射回项目已有的 `agent.ToolResult`。

在 [workflow.go](../../internal/investigation/workflow.go) 中查找 `Probes`。它接收已有的 `Registry` 接口。没有提供远程工具时，之前的 L5 命令仍走进程内注册表。选择 MCP 后，范围核验、单次授权、预算和证据编号仍由宿主管理。

这也解释了动态发现的边界。客户端能读到新工具的参数，模型和主管仍需要理解它的业务含义并获得授权。服务端多注册一个工具，不会自动扩大原来的排障权限。

### 给其他 MCP Host 使用

可以在当前目录构建一个本机程序，再让支持 stdio 的 Host 启动它。

```powershell
$exe = Join-Path $env:TEMP 'agentforge-protocols.exe'
go build -o $exe ./cmd/protocols
$exe
```

Host 的 command 使用上面打印的绝对路径，args 使用以下 JSON 数组。

```json
["mcp","--case","counter","demo/shop"]
```

标准输出只允许协议帧，手动启动后等待输入属于正常行为。没有改动任何现有客户端配置。MCP 客户端只能调用服务端提供的样本工具，不能改目标，也没有重启、部署或执行 shell 的工具。

## 4. 用 Go 实现 A2A Agent

打开 [a2a.go](../../internal/protocols/a2a.go) 的 `NewAgentHandler` 和 `execute`。服务使用 [A2A Go SDK](https://github.com/a2aproject/a2a-go)，发布两个技能。`login` 排查登录异常，`backup` 查询备份时效。这里只接受一个目标词，客户端无法替换本地绑定的站点。

任务的成功路径为 `SUBMITTED → WORKING → COMPLETED`。执行失败会产生 `FAILED`，主动取消可产生 `CANCELED`。只有成功的调查才发布 `Artifact`。如果结论是 `inconclusive`，任务仍可以是 `COMPLETED`。这表示排障过程完整执行，现有证据不足以给出确定结论。

对外交付任务编号、目标、窗口、脱敏后的聚合读数、Fact 和 Assessment。完整 ADK 会话、主机清单、内部规划模型与原始日志留在宿主。默认任务库在内存中，SDK 复制任务时使用 gob，故需为 Data 中保存的 Go 类型注册 `Artifact`。网络上传递的是 JSON。

## 5. 用两个终端体验异步任务

两个终端都进入 `backend/investigator`。终端 A 运行以下命令，记录打印的 `PORT`。

```powershell
go run ./cmd/protocols serve --case backup demo/shop
```

终端 B 请求 Agent Card，提交一次任务，再用返回的编号查询。

```powershell
$port = Read-Host '终端 A 打印的 PORT'
$card = Invoke-RestMethod "http://127.0.0.1:$port/.well-known/agent-card.json"
$card.skills | Format-Table id,name,description
go run ./cmd/protocols submit $port backup
$taskID = Read-Host '上一行 SendMessage 后面的任务编号'
go run ./cmd/protocols get $port $taskID
```

这个案例返回 `stale`。如果还是 `WORKING`，再次执行 `get` 即可。不要重新执行 `submit`，那会创建另一份任务。终端 A 用 Ctrl+C 停止。

阅读 [client.go](../../internal/protocols/client.go) 的 `Discover → Submit → Wait → ReadReport`。本课设置 `ReturnImmediately: true`，用 `GetTask` 查询同一个编号。`demo` 的轮询间隔从 10 ms 增加到最多 500 ms。等待超时不等于对方停止工作。运行中的任务可通过 `go run ./cmd/protocols cancel $port $taskID` 请求取消。样本通常结束很快，因此自动化测试使用可控的阻塞任务来验证取消。参阅 [A2A 规范](https://a2a-protocol.org/latest/specification/)。

- JSON-RPC ID 标识一次收发。
- Task ID 标识一件委派的工作，在多次收发之间保持一致。
- Context ID 用于关联上下文，本课没有提供跨任务记忆。
- E001 等证据编号只在一份报告内有效。客户端检查任务编号、目标类型、窗口和引用是否一致。

## 6. 对照与验收

```powershell
go run ./cmd/protocols demo --case 429 demo/shop
go run ./cmd/protocols demo --case backup --goal backup demo/blog
go test -count=1 -v ./internal/protocols ./cmd/protocols
go test -race -count=1 ./internal/protocols ./cmd/protocols
```

429 场景只查四项，不读取连接池。博客备份为 `fresh`，与商城的 `stale` 隔离。最后一条命令需要支持 Go race 的 C 工具链。

- [MCP 测试](../../internal/protocols/mcp_test.go) 验证自动发现、六种查询、重复键、跨站点和日志限制。
- [A2A 测试](../../internal/protocols/a2a_test.go) 验证查询进行中的任务、失败、取消、未知任务、错误引用、地址限制及实际工具调用次数。
- [命令行测试](main_test.go) 用真实的标准输入输出子进程与本机 HTTP 服务验证一键演示和独立提交、查询。

本课使用 [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) v1.9.1 与 A2A Go SDK v2.9.0。只面向单用户的本机教学。A2A 只监听 `127.0.0.1` 随机端口，不接受外部地址或跨端口跳转。没有多用户鉴权，本机能访问端口的程序也可能访问课堂任务。停止服务后任务丢失。当前不做跨机器部署、持久任务恢复或推送通知。

**[第三课 · 结构化输出与事实校验](../l6/README.md)** 进一步检查读数能否支持结论。当前版本的 Artifact 增加了必需的 `readings` 聚合读数。接收端会重新生成摘要、信号、证据分组和结论，拒绝读数缺失或内容矛盾的报告。请用同一版本的课堂程序启动两端。
