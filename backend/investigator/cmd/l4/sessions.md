# L4.1 · 多轮对话和多任务隔离

同一句“现在呢？”在商城任务里可能指采样覆盖，在博客任务里可能指 5xx。**先用用户和任务找到对话，再用对话确定要查什么，最后用本次授权的工具重新查。**

## 一、看一次交错对话

在 `backend/investigator` 中运行。沿用 L4 的 ADK Go、模拟模型和本地样本，无需 API Key。

```powershell
go run ./cmd/l4 --sessions
```

| 顺序 | 用户 | 任务名 | 绑定目标 | 用户输入 | 本次工具 |
|---|---|---|---|---|---|
| 1 | kael | api | demo/shop | 查采样覆盖 | scrape_status |
| 2 | kael | blog | demo/blog | 查 5xx | http_overview |
| 3 | alice | api | demo/blog | 查 5xx | http_overview |
| 4 | kael | api | demo/shop | 现在呢？ | scrape_status |

看最后一行。如果只按用户找历史，kael 上次查的是博客。如果只按任务名找，api 上次属于 alice。用两个字段一起查，才能拿到第 1 行。这四次提问使用同一个进程、同一个会话服务，共创建三条会话。

## 二、自己切换任务

```powershell
go run ./cmd/l4 --chat kael
```

在出现的 `>` 后逐行输入。任务名只能用小写字母、数字和连字符，并以字母开头。

```text
/new api demo/shop
查采样覆盖
/new blog demo/blog
查 5xx
/use api
现在呢？
/state
查 5xx
再查一次
/quit
```

- `/state` 应显示 `kael/api · demo/shop · api · 15m0s · 已提问 2 次`。这里第一个 api 是你取的任务名，第二个 api 是清单里的服务名。
- 第 2 问仍查采样。第 3 问明确换了指标，第 4 问应沿用 5xx，仍查商城。重复查询固定样本时数字相同。
- 新开 `go run ./cmd/l4 --chat alice`，尝试 `/new api demo/shop` 会被拒绝。换成 `/new api demo/blog` 就能创建。创建或切换失败后会取消选中，防止下一问误用原任务。
- 每次启动进程都从空会话开始。要观察同一进程里两个用户的隔离，请用 `--sessions`。原来的 `go run ./cmd/l4 demo/shop` 仍是单次事件演示。

## 三、沿着代码看一次追问

### 1. 会话怎么找

在 [chat.go](chat.go) 中，`demoTasks()` 只创建一次。它把模型、数据读取器、授权函数传给 [NewTasks](../../internal/adkrun/session.go)。关键字段是一个结构体作为 Go map 的键。

```go
type TaskKey struct{ UserID, TaskID string }
```

两个字段都是字符串，Go 可以按值比较。`TaskKey{"kael", "api"}` 和 `TaskKey{"alice", "api"}` 会命中不同记录。固定的 ADK 应用名为 `agentforge`，`UserID` 对应用户，`SessionID` 对应任务名。创建时明确调用 `sessions.Create`，追问时关闭自动创建，输错任务名会收到错误。

| 对象 | 保存什么 | 何时更新 |
|---|---|---|
| ADK Session | 当前任务的用户消息、工具事件、模型回答 | ADK Runner 追加事件 |
| ADK State | `target`、`service`、`window`、`turns` | 创建时写初值，接受提问时通过 `WithStateDelta` 更新问次 |
| Go 的 `task` | 授权目标、窗口长度、清单快照、任务锁 | 创建时绑定，后续不能换绑 |
| Go 的 `investigation.Session` | 本次提问的调用预算、工具缓存和证据账本 | 每次提问重建 |

State 使用[会话范围的普通键](https://adk.dev/sessions/state/)。如果把 `target` 存在同一个用户共享的 `user:target` 里，切到博客就可能改掉商城任务的目标。本例没有分享记录。[L4.5](memory.md) 中用户可以选择特定工具观测供同范围的其他任务检索，会话状态仍然各自隔离。

### 2. 模型怎么理解“现在呢？”

[Ask](../../internal/adkrun/session.go) 会找到原任务。[invoke](../../internal/adkrun/runner.go) 为这次提问新建 ADK Runner，传入之前的会话服务和同一组用户、任务标识。ADK 找到旧事件并加上新问题。[模型适配器](../../internal/adkrun/model.go) 将事件转换成模型请求。以第 4 行为例，两次请求依次包含这些消息。

```text
第一次请求
  user        查采样覆盖
  assistant   采样覆盖，实例 3/3，网关 2/2。[E001]
  user        现在呢？

第二次请求保留上面三条，再追加
  assistant   申请 scrape_status，调用 ID 为 c1
  tool        返回本次采样结果，关联 c1
```

[chooseTool](main.go) 是课堂用的确定性规则。识别“采样”“覆盖”“HTTP”“请求”“5xx”等关键词，省略指标时看上一条回答，缺少线索就请求说明。可以试试开个空任务，直接问“现在呢？”。它没有内置任何用户、任务或读取器。真实模型会自行决定是否申请工具，业务代码仍需核验回答使用的证据。

`priorTurns` 最多带四组已完成的文字问答，跳过中断的半轮和旧工具记录。原始事件仍留在 ADK 内存服务里。这个限制只控制发送给模型的上下文，长驻服务还需要单独设计会话清理。[L4.3](context.md) 还会在上面的消息前加上只读范围和任务背景，因此第一轮滑出窗口后仍然能够回顾原始目标。

### 3. 怎么保证本轮读的是正确数据

1. `Ask` 再次检查用户权限，按任务里固定的目标和窗口长度重新 `Bind`。“最近 15 分钟”可以向前滚动。服务、清单版本、API 实例或网关发生变化时停止，重新建任务。
2. [RunWith](../../internal/investigation/runner.go) 创建新的执行环境。工具只能读绑定范围，读取前再检查权限。聊天里的目标名或被改写的 State 都不能让工具改查其他应用。
3. 两次提问中模型都可能给出 `c1`。ADK 在整个会话里配对调用，因此桥接层分别写入 `t1-c1` 和 `t2-c1`，发回模型前去掉本轮前缀。一个问题内重复的 ID 仍会被拦截。
4. 证据编号只在一次提问里有效。两次回答都标记 `E001`，对应两次独立读取。阅读时要连同用户、任务、问次一起看，旧回答只能提供上下文。

### 4. 两句话同时到达怎么办

锁住全局 map 只用于管理任务记录。执行时每个任务有自己的 `sync.Mutex`。同一任务的第二个请求遇到 `TryLock` 失败会立即返回 `ErrTaskBusy`。不同任务能并行执行。通过 `defer` 释放锁，出错或取消后可以继续提问。ADK 已经接收、但后来中断的问题会计入问次，被拒绝的并发请求不会计入。

课堂身份由命令行指定，只有模拟权限。真正接入多人服务时，应由经过认证的宿主提供用户身份。这里的内存会话和互斥锁只在一个进程内生效。下一课 [L4.2](persistence.md) 使用 `--db` 选择持久化会话并协调同机多个进程，仍不共享跨任务记忆。

## 四、用测试验证

```powershell
go test -count=1 -v ./cmd/l4 ./internal/adkrun ./internal/agent/providers/chat
```

- [交互测试](chat_test.go) 检查任务切换、追问和授权失败后清空选中状态。
- [会话测试](../../internal/adkrun/session_test.go) 使用真实 ADK Runner 检查模型实际收到的消息。`TestFollowUpUsesFreshScopeAndEvidence` 让时钟前进一分钟，5xx 从 5 变成 0，并断言两次读取、每次只有一份新证据。其他测试覆盖同名任务、清单变化、撤权、取消与并发。
- [历史裁剪测试](../../internal/adkrun/history_test.go) 验证四组问答的上限。[模型协议测试](../../internal/agent/providers/chat/history_test.go) 用本机 HTTP 服务检查 OpenAI 和 DeepSeek 请求中的角色和回答，没有调用云端。
