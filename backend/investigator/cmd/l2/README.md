# L2 · 从工具申请到最终回答

L1 结束在 `finish_reason=tool_calls`。此时模型知道有一个名为 `http_overview` 的工具，还没有拿到任何 HTTP 统计。L2 要让 Go 程序把这次申请变成一份可以核对的结果，再交给模型。

## 第一步，先看一次往返

在 `backend/investigator` 下运行。全程只使用本机临时 HTTP 服务、OpenAI Go SDK 和内嵌样本。没有云端开关，不读取模型密钥。

```powershell
go run ./cmd/l2 demo/shop
```

```text
用户问题 ──→ 第一次 POST，带两个工具的声明
                      ↓
          模拟模型申请 http_overview({})，ID 为 c1
                      ↓
          Go 程序检查参数和权限，查询一次，分配 E001
                      ↓
          第二次 POST，消息按 user → assistant → tool 排列
                      ↓
          模拟模型从收到的证据生成回答
```

终端打印两份 SDK 实际发出的 JSON。第一份里找 `tools`，第二份里找 `messages`。模拟模型按脚本选择工具，最后一句话从 `tool.content` 读数。没有用模型推理，也没有调用真实监控。换成 `demo/blog` 可以验证回答确实随输入改变。

## 第二步，理解为什么要把申请也发回去

假设模型连续两次都想查 HTTP 统计，光看工具名，无法知道哪份结果属于哪次查询。下面是第二次请求里最重要的三条消息，为便于阅读省略了范围、网关等字段。

```json
[
  {"role":"user","content":"商城 API 最近 15 分钟有多少次请求和 5xx？"},
  {"role":"assistant","tool_calls":[
    {"id":"c1","type":"function","function":{"name":"http_overview","arguments":"{}"}}
  ]},
  {"role":"tool","tool_call_id":"c1","content":"{\"evidence_id\":\"E001\",\"data\":{\"api\":{\"requests\":200,\"errors_5xx\":5}}}"}
]
```

- `assistant` 保存原申请，`tool` 保存处理结果。`tool_call_id` 必须等于 `tool_calls[0].id`。同名但 ID 不匹配时停止，不能发出第二轮。
- `c1` 由模型端提供，配对这一轮消息。`E001` 由宿主提供，给本次调查中的第一份证据编号。两者用途不同。
- 在 [Chat Completions 工具协议](https://api-docs.deepseek.com/guides/tool_calls/) 中，参数和此处的工具结果用字符串传输。SDK 负责转义。Go 工具收到 `json.RawMessage`，只需序列化一次自己的业务结果。
- 本课固定做一次工具往返。第一轮必须恰好申请一个工具，第二轮只收文字回答。多次申请、错误 ID、工具失败和截断都会停止，不会无限重试。通用循环留到 L3。

读 [RoundTrip 和 AppendResult](../../internal/investigation/turn.go)，找到两行 `model.Complete` 与中间的一行 `registry.Execute`。然后看 [SDK 消息转换](../../internal/agent/providers/chat/provider.go)，一组配对消息如何变成模型端的格式。

## 第三步，用人类能运行的命令核对数据

```powershell
go run ./cmd/af metrics --window 15m --json demo/shop
go run ./cmd/l2 --tool scrape_status demo/shop
go run ./cmd/l2 demo/blog
```

| 工具 | 回答的问题 | 商城 15 分钟样本 |
|---|---|---|
| `scrape_status({})` | 这次有多少成员提供样本 | API 实例 3/3，网关 2/2 |
| `http_overview({})` | 这段时间的请求数和 5xx 数是多少 | API 200 次请求、5 次 5xx，网关也观察到 200 次和 5 次 |

API 层的 5xx 占比为 5 ÷ 200，即 2.5%。同一批请求经过网关和 API，不能跨层求和。仅凭全服务计数不能确认登录接口是否恢复。`af status` 描述实例就绪情况，`scrape_status` 描述样本覆盖，某个实例未就绪也可能有采样。

CLI 与工具共享 [Metrics](../../internal/source/metrics.go)。命令行可选 `5m`、`15m`、`1h`，默认 `15m`。L2 固定 15 分钟，时钟对齐第 7 版清单。商城和博客都叫 `api-01`，目标和计数各自独立。这里的覆盖只表示该窗口里有样本，不能据此推断每个时刻都采集成功。

## 第四步，亲手实现 http_overview

只改 [practice_test.go](practice_test.go) 里的 `yourHTTPOverview.Execute`。普通演示使用[参考版](../../internal/diagnostics/metrics.go)。这项练习将你写的工具注册进同一个注册表，实际运行两轮本机请求。

```powershell
go test -count=1 -v ./cmd/l2 -run '^TestHTTPPractice$' -practice
```

先跑一次看失败原因，再按下面三小步修改。每完成一步都重跑这条命令。

1. **拒绝多余参数。** 在占位返回之前加下面的代码。`struct{}` 没有任何字段，`&struct{}{}` 是一个空结构体值的指针。解码器拒绝未知字段，传入 `{"app":"other"}` 就会报错。此时查询次数必须为零。

   ```go
   if err := tools.DecodeArguments(args, &struct{}{}); err != nil {
       return "", err
   }
   ```

2. **读取限定范围。** 调用 `t.reader.Overview(ctx, t.scope)`，拿到统计和错误。出错就返回空字符串与该错误。暂时保留占位返回时，可用 `_ = overview` 避免 Go 报变量未使用，第三步再删掉这一行。
3. **返回 JSON。** 删除占位返回，用 `json.Marshal(overview)` 将统计转换为字节切片，返回 `string(body)` 和序列化错误。工具只负责数据。注册表填写调用 ID，`RoundTrip` 添加证据编号。

测试先传额外的 `app`，再用合法的 `{}` 分别查询商城和博客。预期每个合法案例只查一次，得到 200/5 与 37/0。普通 `go test ./...` 跳过个人练习。

## 第五步，检查边界

用户选应用，宿主在第一次模型请求前绑定目标、默认 HTTP 服务、成员、网关、清单版本和时间范围。模型只有空对象这一种合法参数。读取前会再次检查当前授权、清单版本和成员。这个演示只允许两个预设目标，未接入真实用户认证。

| 哪一层 | 检查内容 |
|---|---|
| 工具声明 | 告诉模型允许申请哪些工具，参数形状是什么 |
| [工具注册表](../../internal/tools/registry.go) | 按白名单派发，拒绝非法调用与重复的顶层参数名 |
| 工具执行方法 | 无参数工具只接受一个空对象 |
| 数据源 | 当前主体能否读取这个范围，范围是否仍和清单一致 |
| 调查程序 | 保留原始申请，核对结果 ID，限制执行次数 |

注册表与参数解析基于归档提交 `f5fde2e`。仅迁入通用工具代码和测试，文件读写工具仍在归档中。

```powershell
go test -count=1 -v ./internal/investigation -run '^Test(ToolRoundTrip|WrongCallID|RoundTripStops)$'
go test -count=1 ./internal/agent/... ./internal/tools ./internal/diagnostics ./internal/cli ./cmd/l2
```
