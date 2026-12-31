# 第 3/8 课 · L6 结构化输出、Guardrails 与事实校验

商城登录变慢。E004 表示有三条数据库超时事件，E005 表示连接池等待次数从 2 变为 2。能确认发生了超时吗？能确认连接池耗尽吗？前者有计数支持。后者既缺少请求级证据，也缺少连接池饱和度指标。

本课在 `backend/investigator` 运行。沿用 L5 离线调查与六个只读工具，无需密钥、Docker、SSH 或网络。命令使用离线模型，可以将任意候选回答从标准输入送入同一套校验流程。仅连接本地合成样本。

## 1. 让同一份回答跑两次

```powershell
go run ./cmd/l6 --case pool    --proposal rising demo/shop
go run ./cmd/l6 --case counter --proposal rising demo/shop
```

两次送给校验器的回答完全相同。

```json
{
  "claims": [
    {"kind":"confirmed","fact_key":"pool_waits_rising","evidence_ids":["E005"]}
  ],
  "next_check": "trace"
}
```

| 关卡 | pool | counter |
|---|---|---|
| 格式符合 Schema | 通过 | 通过 |
| 本次调查存在 E005 | 通过 | 通过 |
| E005 来自连接池工具 | 通过 | 通过 |
| 当前等待次数大于上期 | 38 > 2 | 2 = 2 |
| 输出 | completed，确认等待次数增加 | partial，unsupported_claim，仅保留已核验的证据 |

第二条出现 `exit status 3` 是预期的教学结果。运行 `go run ./cmd/l6 demo/shop` 看一份合格报告。即使提案只选择了登录异常和数据库超时，宿主仍会附上 E005 这条反证。报告的 completed 表示调查和校验完成，故障可能仍在发生。

## 2. Structured Output 把一句话拆成三个可检查的问题

1. `kind` 指定结论强度。观察到事件、提出假设、列出反证各有不同含义。
2. `fact_key` 指定可验证的命题。例如 `pool_waits_rising` 可以直接用两个整数比较。
3. `evidence_ids` 列出本次调查中支持命题的证据。例如 `["E005"]`。编号只在对应运行内有效。

先读 [proposal.schema.json](../../internal/report/proposal.schema.json)，再读 [validate.go](../../internal/report/validate.go)。Go 结构体提供类型，JSON Schema 限定必填字段、枚举、数组长度、重复编号和额外字段。直接把 JSON 解码成结构体可能让缺字段变成零值，先解成 map 又可能吞掉重复键。因此 decode 在解析为 map 之前用 `jsontext.Value.IsValid` 检查原始字节，包括嵌套的同名键。

有些推理服务可在生成过程中限制下一步允许的输出。本课采用另一种可离线练习的实现，把 Schema 放进系统提示，接收响应后用 Go 再执行相同的 Schema。课堂模型和预设样本都实现项目已有的 `agent.LLMProvider`，没有调用云端 API，也没有开启供应商原生的约束解码。

```powershell
go run ./cmd/l6 --schema
go run ./cmd/l6 --case pool --json demo/shop
```

模型只能提交上面的小提案。最终报告还带运行编号、范围、数字、时间和证据质量，这些字段都由宿主填写。模型可选择下一项只读检查的枚举，最终只展示建议，不执行命令。

## 3. Guardrails 在流程里放在哪些位置

```mermaid
flowchart TD
    A[本次调查的工具账本] --> B[复核归属、窗口、工具顺序和读数]
    B -->|不可信| F[failed 不披露内容]
    B -->|已核验| C[预扣一次调用 只发事实和 Schema]
    C --> D[检查结束原因、大小和结构]
    D --> E[检查引用、证据关系和建议]
    D -->|拒绝| P[partial 仅显示已核验读数]
    E -->|拒绝| P
    E -->|通过| G[由宿主渲染 completed]
```

- **输入护栏**在 [Replay](../../internal/investigation/replay.go) 中。同一运行、站点、服务、清单版本、主机范围和 15 分钟窗口才能合并。编号必须连续。第一个编号正确不代表整组读数可信。
- **执行护栏**在 [Generate](../../internal/report/generate.go) 和 [RequestProposal](../../internal/investigation/planning.go) 中。最后一次调用与规划共享 6 次上限，只给模型事实投影，不给工具、原始日志和主机名。只接受正常结束的单条助手回答，上限 2 KiB。预算不足不发请求，超时、截断和坏回答都不重试。
- **输出护栏**在 [Build](../../internal/report/validate.go) 中。先核对每个引用，再按事实键检查证据内容、断言强度和建议。任一条不合格就丢弃整份提案。错误码和证据仍可供人工接手。
- **展示边界**在 [render.go](../../internal/report/render.go) 和 [fallback.go](../../internal/report/fallback.go) 中。模型无法自填数字或插入自由格式的操作指令。未核对的链路、恢复演练和已知反证不能被提案悄悄删掉。

直接调用 `report.Build(raw, set)` 时，set 必须来自宿主持有的本次内存账本。它不知道外部请求期望的运行编号，也不知道模型用量。整次调查应使用 `Generate`，额外比对报告的 RunID、目标和范围，并填写 usage。仅把旧 JSON 重新反序列化无法恢复宿主的运行标记。

## 4. 跟着 Go 代码验证一句话

1. [observations.go](../../internal/investigation/observations.go) 中的 `derive` 接收读数。对于 `db_pool`，只有 `Waits > PreviousWaits` 才产生 `rising`。数值缺失、负数和 null 会被拒绝。
2. [rules.go](../../internal/report/rules.go) 为本次证据构建可支持的事实。E005 是 `not_rising` 时，只能作为连接池等待未增加的反证。E004 即使编号真实，也不能代替 E005 判断等待变化。
3. [validate.go](../../internal/report/validate.go) 检查提案的事实键、强度和整组引用。顺序无关，不能缺失、重复或掺入无关证据。建议也要与目标匹配，登录排障不能借用备份时效检查。
4. [render.go](../../internal/report/render.go) 将校验后的结论放入已确认、假设、反证、已排除、未检查和下一步。初始读数只展示一次所属的窗口和服务，网关和 API 继续分开计数。

| 断言 | 可接受的证据 | 不能推出的结论 |
|---|---|---|
| 观察到数据库超时 | 日志覆盖完整，超时计数大于零 | 某次登录失败一定由数据库导致 |
| 连接池压力可能上升 | 登录异常，超时与等待增加同时出现，引用日志和连接池读数 | 已经确认连接池耗尽 |
| 连接池等待没有增加 | 当前等待次数小于或等于上期 | 每个实例都没有局部拥塞 |
| API 没有流量 | 请求分母为零 | 服务恢复 |
| 备份在时效内 | 目标服务的时效为 fresh | 已通过恢复演练 |

`db_root_cause` 和 `recovered` 特意保留在提案词表中，演示“表达合法，证据不足”。当前六种工具都无法直接确认这两项。

## 5. 动手改一条 JSON

下面的命令会通过校验。把 E004 改成 E005，看看结果和改成 E999 有什么区别。

```powershell
'{"claims":[{"kind":"confirmed","fact_key":"db_timeout","evidence_ids":["E004"]}],"next_check":"trace"}' |
    go run ./cmd/l6 --proposal stdin demo/shop
```

还可以用预设反例验证各种边界。

```powershell
go run ./cmd/l6 --proposal forged demo/shop
go run ./cmd/l6 --case pool --proposal cause demo/shop
go run ./cmd/l6 --case logs-down demo/shop
go run ./cmd/l6 --case idle demo/shop
go run ./cmd/l6 --case backup demo/blog
```

| stop_reason | 例子 |
|---|---|
| invalid_structure | 多写一个 text 字段、漏填字段、重复键或非法枚举 |
| invalid_reference | E999 不在本次账本中 |
| unsupported_claim | E005 读数持平却说上升，或用相关性确认因果 |
| check_not_allowed | 事实正确，但建议与当前调查不匹配 |
| incomplete_investigation | 只完成了部分调查，仍需要继续收集证据 |
| invalid_ledger | 混入旧调查，范围冲突，读数不合法 |

编译后的命令用 0 表示完成，3 表示降级，1 表示失败，2 表示用法错误，130 表示取消。若自动化依赖退出码，先 `go build -o "$env:TEMP\af-l6.exe" ./cmd/l6`，再调用编译好的程序。`go run` 自身会包装非零退出码。

## 6. 上一课的 A2A 怎样受益

[发送端](../../internal/protocols/a2a.go) 与 [接收端](../../internal/protocols/client.go) 沿用第二课的简版 Artifact，增加必需的 `readings` 聚合读数。发送端从本次账本重算事实，去掉 scope 及缺采主机名。接收端用相同算法复算事实、摘要、证据归类、结论与建议。缺少 readings 的旧报告会被拒绝，需要用本课代码同时启动两端。这条路径不追加模型请求，也不发送 L6 完整报告。

如果对方把输入读数、摘要和结论一起伪造成自洽的一套数据，仅靠复算无法识别。当前实现依赖宿主信任的数据源，不提供远端身份认证、数据来源证明或对任意自然语言的真假判断。

```powershell
go run ./cmd/protocols demo --case counter demo/shop
go test -count=1 -v ./internal/report
go test -count=1 ./internal/investigation ./internal/protocols ./cmd/l6 ./cmd/protocols
```

建议先读 [TestRealIDWrongFact](../../internal/report/validate_test.go) 和 [TestGenerateReservesOneCallAndNeverRetries](../../internal/report/generate_test.go)。前者证明引用和断言的关系，后者验证错误处理不会额外消耗模型预算。

[第四课](../l7/README.md) 继续讨论权限、安全与人工介入。能确认连接池等待上升之后，谁有权批准重启、批准多久有效、执行前如何核对现场，是另一组独立的问题。
