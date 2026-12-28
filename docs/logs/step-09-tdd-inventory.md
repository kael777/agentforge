# Step 9 · 用 TDD 设计 Inventory 资源清单

2026-12-26 · AgentForge 开发日志

**Inventory（资源清单）是一份供人和程序共同查阅的部署记录。** 在 AgentForge 里，它列出一个环境有哪些主机、应用和服务，记录每个服务应该部署几份、分别在哪台主机上运行、有哪些监听端点，以及哪些网关应该把请求转给它。

假设你刚接手商城，想查它的 API。值班同事只告诉你应用名叫 `shop`。翻开 `demo` 环境的清单，你能查到这三行。

| 应用 | 服务 | 实例 | 部署主机 | 监听端口 |
|---|---|---|---|---|
| shop | api | api-01 | node-a | 15555 |
| shop | api | api-02 | node-b | 15555 |
| shop | api | api-03 | node-c | 15555 |

这张表就是一份最小的 Inventory。即使监控暂时失联，你仍然知道应该检查哪三个实例。它们此刻是否就绪，需要另外读取观测数据。

## 一、从一份清单到一次状态查询

### 把表格写成程序能读取的 JSON

把三行共有的应用名和服务名提到外层，三个副本放进 `instances` 数组。再补上两个 Nginx 网关和一条商城路由，就得到下面这份小型 `inventory.json` 示例。

```json
{
  "schema_version": 2,
  "environment": "demo",
  "revision": 7,
  "hosts": ["edge-a", "edge-b", "node-a", "node-b", "node-c"],
  "gateways": [
    {"id": "gw-a", "host": "edge-a"},
    {"id": "gw-b", "host": "edge-b"}
  ],
  "applications": [
    {
      "id": "shop",
      "default_http_service": "api",
      "services": [
        {
          "id": "api",
          "type": "api",
          "protocol": "http",
          "min_ready": 2,
          "instances": [
            {"id": "api-01", "host": "node-a", "endpoints": [{"name": "business", "protocol": "http", "port": 15555}]},
            {"id": "api-02", "host": "node-b", "endpoints": [{"name": "business", "protocol": "http", "port": 15555}]},
            {"id": "api-03", "host": "node-c", "endpoints": [{"name": "business", "protocol": "http", "port": 15555}]}
          ]
        }
      ]
    }
  ],
  "sites": [
    {
      "application": "shop",
      "domain": "shop.example.test",
      "gateways": ["gw-a", "gw-b"],
      "routes": [{"prefix": "/api/", "service": "api"}]
    }
  ]
}
```

这里有两个容易混淆的数字。**计划部署 3 个实例**，由 `instances` 里的三条记录决定。**计划摘除副本时至少要保留 2 个就绪实例**，由 `min_ready` 决定。即使已经有两台就绪，第三台的状态也要交代清楚。

### 人和程序如何查同一份清单

假设值班人有权查看商城，在终端输入 `af status --service api demo/shop`。按设计，程序会依次完成下面三步。

1. **找到服务。** 选中 `environment` 为 `demo` 的清单，在 `applications` 中找到 `shop`，再在它的 `services` 中找到 `api`。
2. **列出检查对象。** 读出 `instances` 的三条记录。要核对入口时，再从 `sites` 查到两台网关都应该把商城的 `/api/` 请求转给这个服务。
3. **逐个对照观测。** 本轮只有 `api-01` 和 `api-02` 返回就绪报告。用清单里的三个实例逐个匹配，便能定位到缺少报告的是 `node-c` 上的 `api-03`。

预期的终端输出可以这样呈现。

```text
demo/shop  服务 api  清单版本 7
api-01    node-a:15555    就绪
api-02    node-b:15555    就绪
api-03    node-c:15555    未知（本轮无观测）
已观测 2/3，确认就绪 2，未知 1
```

如果程序只数收到的报告，就会显示「2/2 正常」。**清单提供了判断覆盖率所需的分母。** 这也是下面第一条测试要保护的行为。

> 本文用合成数据推演设计，示例输出与实际版本可能有差异。[首版离线 CLI](../../backend/investigator/README.md) 已支持 `af inventory` 和 `af status`，仅加载两个内嵌站点并汇总各自的模拟网关状态。真实清单加载、身份认证、网关探测和 Agent 查询尚未实现。

## 二、TDD 从一条能暴露问题的测试开始

测试驱动开发（Test-Driven Development，TDD）的第一步是把需求写成能判断对错的例子。「能准确查询服务健康状态」太笼统。把它缩小到一次查询，就能写出明确的预期。

> 给定商城 API 的三个预期实例，只收到 api-01 和 api-02 的就绪报告时，结果应显示已观测 2/3，列出缺失的 api-03，并保留前两个实例的就绪信息。

### 红灯 · 先证明测试能抓住错误

假设第一版程序只遍历收到的报告。两份报告都显示就绪，程序就会得出「2/2 正常」。这时测试应当指出两处差异。

| 检查项 | 有缺陷的算法会得到 | 测试期望 |
|---|---|---|
| 预期实例数 | 2 | 3 |
| 缺少观测的实例 | 空 | api-03 |

红灯时要读失败信息。编译错误、样本没加载和断言不成立都能让测试失败，只有最后一种能在这里证明测试确实抓住了漏算实例的问题。

### 绿灯 · 用最小改动满足预期

先在内存中放两组数据。一组是清单中登记的实例，一组是本轮收到的观测。按清单逐个查找观测，找不到就记录缺口。

```text
预期成员    api-01     api-02     api-03
本轮观测    就绪       就绪       缺失
汇总        预期 3，已观测 2，确认就绪 2，未知 1
```

做到这一步，已经能验证统计逻辑。接入 SSH、Docker 或监控系统可以留到后续单独测试。

### 重构 · 保持行为，整理实现

等测试通过后，再把「按实例标识匹配观测」和「汇总服务状态」拆开。每次调整都重跑同一批测试。若准备改变业务规则，例如过期样本能否算作本轮观测，就先补一个描述新规则的失败用例，开始下一轮。

### Go 表驱动测试怎样帮上忙

把输入和预期放进一张表，每一行只改变一个条件。这里固定清单中的三个实例，观察哪些数字应该随输入改变。

| 本轮输入 | 已观测 | 确认就绪 | 确认未就绪 | 未知 |
|---|---|---|---|---|
| 三个实例都报告就绪 | 3/3 | 3 | 0 | 0 |
| api-03 明确报告未就绪 | 3/3 | 2 | 1 | 0 |
| api-03 没有报告 | 2/3 | 2 | 0 | 1 |
| api-03 没有报告，api-01 的同一份报告重复送达 | 2/3 | 2 | 0 | 1 |
| api-03 没有报告，混入博客的 api-01 | 2/3 | 2 | 0 | 1 |

在 Go 里，切片保存这些用例，循环负责执行，`t.Run` 给每行一个独立的名字。TDD 决定什么时候写测试，表驱动决定怎样组织测试。两者可以一起使用，也可以独立使用。

### Endpoint

商城新增了一个发送邮件的 Worker。它主动从队列取任务，不接收业务请求。监控程序仍需要从它的 19091 端口拉取指标。原先的 `Instance.Port int` 只能记一个数字。即便改成 `*int`，也只能表达有无端口，无法说明谁该使用它。

**第 1 步，先写出一条会失败的测试。** 下面是[测试实际读取的服务样本](../../backend/investigator/internal/inventory/testdata/worker.json)。它应该通过校验，但把它选为商城的默认 HTTP 服务应该失败。旧实现只检查服务名存在，错误地接受了这个选择。

```json
{
  "id": "email-worker",
  "type": "worker",
  "protocol": "none",
  "min_ready": 1,
  "readiness": {
    "metrics": {"endpoint": "metrics", "metric": "worker_ready"},
    "max_age_seconds": 30
  },
  "instances": [
    {
      "id": "worker-01",
      "host": "node-b",
      "endpoints": [
        {"name": "metrics", "protocol": "http", "port": 19091}
      ]
    }
  ]
}
```

**第 2 步，分清两个 `protocol` 的作用。** 服务的 `type` 说明这个进程做什么。服务的 `protocol` 约定所有副本如何接收业务请求。这里的 `none` 表示没有业务入口。端点的 `protocol` 描述一个具体的监听端口，监控程序可以通过 HTTP 拉取指标。若连监控端口也没有，省略 `endpoints` 即可，无需填入 0。

**第 3 步，按用途查找。** 假设另一个 API 的第一个端点是指标，第二个才是业务，二者都用 HTTP。按下标取第一项或者按协议找第一个 HTTP 都会选错。实例提供一个按用途查找的方法。

```go
business, ok := instance.Endpoint(EndpointBusiness)
```

`ok` 表示是否找到。查上面的 Worker 会得到 `false`。改查 `EndpointMetrics` 会得到 `true` 和端口 19091。要先检查 `ok`，否则 Go 返回的零值很容易被误读为一个实际端口。

**第 4 步，把校验放在信息齐全的那一层。**

| 层级 | 这一层能判断什么 | 会拒绝的例子 |
|---|---|---|
| [Endpoint](../../backend/investigator/internal/inventory/endpoint.go) | 用途、监听协议和 1～65535 的端口范围。当前指标只支持 HTTP | 给真实监听端点填写 `none` |
| [Instance](../../backend/investigator/internal/inventory/types.go) | 同一个实例里，每种用途最多一个端点，端口号互不重复 | 两个名为 `business` 的端点 |
| [Service](../../backend/investigator/internal/inventory/validate.go) | `none` 禁止业务端点。其他协议要求每个实例都有匹配的业务端点 | 服务要求 HTTP，第二个副本只有 HTTP 指标端点 |
| Application | 在本应用内解析默认服务，只允许业务协议为 HTTP 的服务 | 把邮件 Worker 或带 HTTP 管理端口的 gRPC 服务选为默认 HTTP 服务 |

一个实例即使有三个端点，计算 `min_ready` 时也只算一个副本。指标可访问也不足以确认任务消费正常。跨实例的主机引用与端口冲突留给完整 Inventory 校验。

**第 5 步，复跑测试。** 在仓库根目录运行下面的命令。第一条测试展示 Worker 校验通过和默认服务选择被拒绝的全过程。第二条覆盖业务协议匹配及多个副本的情况。

```powershell
Set-Location backend/investigator
go test -count=1 -v ./internal/inventory -run '^TestWorkerMetricsOnly$'
go test -count=1 -v ./internal/inventory -run '^TestService(EndpointContract|ChecksEveryBusinessEndpoint)$'
```

离线教学清单从 v1 迁移到 v2 时，先为服务补齐 `type` 与业务 `protocol`，逐个确认旧端口的用途，再把它移入 `endpoints`。实例的 JSON 解码会拒绝旧的顶层 `port`，避免字段被忽略后误判为无监听。现有运维脚本的服务清单保持原格式。

## 三、扩展到多个应用和服务

清单由负责部署的人维护。假设要把商城的 `api-02` 迁到 `node-c`，那里已有 `api-03` 占用同一地址上的 15555 端口。确认 15556 可用后，负责人可以这样更新清单中的实例记录，并递增清单版本。

```diff
- {"id": "api-02", "host": "node-b", "endpoints": [{"name": "business", "protocol": "http", "port": 15555}]}
+ {"id": "api-02", "host": "node-c", "endpoints": [{"name": "business", "protocol": "http", "port": 15556}]}
```

查询商城仍然用 `demo/shop`。这就是把**业务身份**与**部署位置**分开的好处。

下面摘取[完整教学清单](../superpowers/plans/2026-12-26-af-multi-app-and-handover.md#inventory)中的 HTTP 服务，省略静态资源和 WS。

```text
环境 demo
├── 商城 shop
│   ├── api
│   │   ├── api-01  →  node-a  端口 15555
│   │   ├── api-02  →  node-b  端口 15555
│   │   └── api-03  →  node-c  端口 15555
│   └── catalog
│       └── catalog-01  →  node-b  端口 15556
└── 博客 blog
    └── api
        └── api-01  →  node-a  端口 25555
```

| 资源 | 含义 | 在例子中的作用 |
|---|---|---|
| 环境 Environment | 一组独立管理的资源 | `demo` 只使用离线样本 |
| 应用 Application | 业务与权限归属 | 商城和博客独立管理，可以共用主机 |
| 服务 Service | 应用内承担某项职责的组件 | 商城的 `api` 与 `catalog` 提供不同接口，各有自己的实例池 |
| 实例 Instance | 服务的一个部署副本 | 商城的三个 API 实例提供相同接口，可以分担请求 |
| 端点 Endpoint | 副本上有明确用途的监听端口 | 商城 API 的业务端口是 15555，邮件 Worker 只提供指标端口 19091 |
| 主机 Host | 实例或网关运行的位置 | `node-a` 同时运行商城和博客的 API |
| 网关 Gateway | 可独立检查和加载配置的 Nginx 部署 | `gw-a` 服务两个站点，`gw-b` 只服务商城 |
| 路由 Route | 域名和请求路径与目标服务或静态资源的对应关系 | 商城的 `/api/catalog/` 进入 catalog，其他 `/api/` 请求进入 api |

### 同名实例怎样区分

商城和博客都有 `api-01`，还共用 `node-a`。只按实例名查会串站，加上主机名仍然有歧义。这里用四段标识区分它们。

```text
demo/shop/api/api-01
demo/blog/api/api-01
```

实例记录用主机 ID 引用部署位置。主机地址变化时，只需在可信的主机配置中维护地址映射。迁移实例时，更新清单里的主机引用和端口，保留实例的业务标识。实际迁移还要核对进程和所有相关网关的流量，改完清单只能说明期望位置变了。

### 多个网关怎样共享一组实例

| 入口 | 商城的 API 请求 | 博客的 API 请求 |
|---|---|---|
| gw-a | 商城 API 的三个实例 | 博客 API 的一个实例 |
| gw-b | 商城 API 的三个实例 | 未配置该站点 |

两台网关各自引用同一个商城 API 池，商城仍然只有三个 API 实例。计算服务容量时按完整实例标识去重，排查路由时则逐台核对网关。即使 gw-a 已经应用新配置，也无法据此断定 gw-b 已经生效。

## 四、期望状态与观测状态为什么分开存

**期望状态（Desired State）** 来自清单，描述哪个服务应有哪些实例、部署在哪里、哪些网关应该把请求送过去。

**观测状态（Observed State）** 来自某一时刻的检查，记录实际版本、就绪结果、采集时间和数据来源。没有收到报告时，还应保留超时或采集失败等原因。

如果在实例配置上只加一个 `Healthy bool`，读到 `false` 时就很难区分「探针明确返回失败」和「还没拿到结果」。两种情况的排查方向不同。

- 明确未就绪时，优先核对该实例的启动、依赖和就绪检查结果。
- 观测缺失时，先确认采集通道、时间窗和实例映射。只凭超时无法确认进程已经退出。

实现时先用 Go 内存样本分开保存清单和观测。等关系稳定后，再让 JSON 文件承载可审阅、可版本化的清单。调查记录保留所用清单版本和观测时间，避免今天迁移了实例，昨天的报告也跟着改变。

### ReadinessProbe

邮件 Worker 的 `metrics` 端点提供很多指标。上面样例中的 `readiness.metrics` 选择 `worker_ready` 作为就绪证据。`max_age_seconds` 为 30，表示这份证据在采集后 30 秒内有效。探针请求的超时另行设置。

**第一步，区分没配和配错。** [Service](../../backend/investigator/internal/inventory/types.go) 用 `*ReadinessProbe` 保存可选配置。省略 `readiness` 时指针是 `nil`，服务仍可登记，不能由此推断就绪。写入 `"readiness": {}` 会产生一个非空指针，里面却没有选定任何检查方式，校验会拒绝。

**第二步，用三个指针表示选择。** [ReadinessProbe](../../backend/investigator/internal/inventory/probe.go) 将 HTTP、指标、心跳的参数分开保存。`nil` 表示没选，`&HeartbeatProbe{}` 表示选了心跳，即使它暂时没有专用字段。三个指针有八种组合，其中三种恰好选中一项。

```go
count := 0
if p.HTTP != nil {
    count++
}
if p.Metrics != nil {
    count++
}
if p.Heartbeat != nil {
    count++
}
```

`count != 1` 时返回错误。改成 `else if` 会在第一次命中后跳过其余检查，导致多选也能通过。Go 允许在内存中构造多选的结构体，读取清单后须调用 `Validate()`。探针 JSON 解码还会拒绝未知字段，防止未支持的探针被静默忽略。

**第三步，分层检查。** 配置层检查有效期和选中探针的专用字段。服务层再用每个实例的 `Endpoint(name)` 核对实际声明。两个副本可以使用不同端口，只要都提供了所需的端点。

| 选择 | 首版支持的配置 | 对每个副本的要求 |
|---|---|---|
| `http` | `endpoint` 为 `admin` 或 `business`，`path` 为 `/readyz` 这样的固定路径，不含主机或查询参数 | 对应端点使用 HTTP |
| `metrics` | `endpoint` 为 `metrics`，`metric` 为单个指标名 | 提供 HTTP 指标端点 |
| `heartbeat` | `"heartbeat": {}` | 无需监听端点 |

**第四步，理解接口的用途。** 回看 L0，[调用方](../../backend/investigator/lessons/l0/reference.go)只调用 `model.Complete`，[LLMProvider](../../backend/investigator/internal/agent/provider.go) 用一个方法描述它需要的能力。Go 允许任何实现该方法的类型作为参数传入，无需声明 `implements`。

同样，[状态查询的调用方](../../backend/investigator/internal/ops/checker.go)在 `ops` 包中定义了一个小接口。每个检查器只负责一个预先选好的实例。

```go
type ReadinessChecker interface {
    Check(ctx context.Context) (ReadinessResult, error)
}
```

配置结构体负责保存和校验数据。检查器负责读取证据。[FakeChecker](../../backend/investigator/internal/source/fake_checker.go) 每次返回预设样本或错误。[HTTPChecker](../../backend/investigator/internal/source/http_checker.go) 发送 GET 请求，读取 API 或 WS 管理端口的就绪响应。课程只用本机临时服务演示 HTTP 往返，指标和心跳检查器留待后续实现。

**第五步，用参数注入检查器。** [第一课示例](../../backend/investigator/lessons/readiness/main.go)在外面创建 `source.FakeChecker`，把它传给 `ops.CheckReadinessAt`。调用方只需要调用 `checker.Check(ctx)`。这种写法让 `ops` 无需导入 `source`，同一个函数也能接收[测试中的记录器](../../backend/investigator/internal/ops/checker_test.go)，核对一次查询只读一次数据，已取消的查询读取零次。检查返回后，调用方用同一套规则判断样本是否过期。

在 `backend/investigator` 目录运行 `go run ./lessons/readiness`，即可看到同一份证据在不同时间的判断结果。

**第六步，接入一次 HTTP 往返。** 运行 `go run ./lessons/httpchecker`。在[第二课](../../backend/investigator/lessons/httpchecker/main.go)中，`httptest.NewServer` 负责监听本机随机端口，`context.WithTimeout` 限制单次检查的等待时间。服务端主动报告摘流时，HTTP 503 和 `shutting_down` 一起构成有效的未就绪证据。如果只收到了响应头，正文迟迟没有到达，检查器返回 `unknown` 和超时错误。

第一次把真实请求接入固定时刻的回放函数时，测试出现了 `future_observation`。调用前记录的判断时间早于本次 HTTP 采样。现在 `CheckReadiness` 在收到结果后读取时钟，`CheckReadinessAt` 仍按指定时刻回放。两个入口复用同一套样本有效期规则。

在仓库根目录运行[组合测试](../../backend/investigator/internal/inventory/probe_test.go)与[副本校验测试](../../backend/investigator/internal/inventory/service_test.go)，可看到八种组合和第二个副本缺少 `admin` 端点的错误。

```powershell
Set-Location backend/investigator
go test -count=1 -v ./internal/inventory -run '^Test(ReadinessProbeExactlyOne|ServiceReadinessChecksEveryReplica)$'
```

### 一次检查为什么有两个返回值

邮件 Worker 能否接单和这次探测有没有成功，是两个独立的问题。[就绪结果](../../backend/investigator/internal/ops/readiness.go)放在 `internal/ops` 中，清单里的 `Instance` 不随每一次检查而变化。

| 本轮发生的事 | 实例状态 | Go 调用方拿到的错误 | 观测时间 |
|---|---|---|---|
| 读到有效的 `worker_ready 1` | `ready` | `nil` | 样本时间 |
| 读到有效的 `worker_ready 0` | `not_ready` | `nil` | 样本时间 |
| 读取时超过上下文截止时间 | `unknown`，原因 `probe_timeout` | 原始超时错误 | 省略 |
| 成功读取到一份已过期的样本 | `unknown`，原因 `observation_expired` | 读取成功，没有新的执行错误 | 保留旧样本时间 |

**第一步，读懂状态。** `ReadinessState` 的底层类型是字符串，Go 也允许写入空串或拼错的值。`Valid()` 检查取值是否合法。`unknown` 是合法结论，只有经过时效检查的 `ready` 才能计入确认就绪数。

**第二步，分开状态和错误。** 未来的检查器遇到读取错误时可以直接 `return ops.ProbeFailure(err)`。即使错误被 Go 的 `%w` 包装过，`errors.Is` 仍能识别 `context.DeadlineExceeded`。调用方可以处理原始错误，提供给 Agent 的结果只含固定原因码。`ObservedAt` 使用 `*time.Time`，没有样本时保持 `nil`，JSON 会省略这个字段。

**第三步，用同一份样本重放两次判断。** `AsOf` 接收明确的判断时刻和有效期。下面用 30 秒举例，实际有效期由调用方传入。

```go
at := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
sample := ops.ReadinessResult{State: ops.ReadinessReady, ObservedAt: &at}
limit := 30 * time.Second
atLimit := sample.AsOf(at.Add(limit), limit)
later := sample.AsOf(at.Add(limit + time.Nanosecond), limit)
fmt.Println(atLimit.State, later.State, later.Reason) // ready unknown observation_expired
```

方法使用值接收者，返回新判断，原始样本仍可用于回放。未就绪的证据也会过期。调用方应在统计前使用 `AsOf` 返回的结果，避免直接把历史样本当作当前状态。

从仓库根目录运行[表驱动测试](../../backend/investigator/internal/ops/readiness_test.go)即可看到超时和过期的区别。全部样本由测试在内存中生成。

```powershell
Set-Location backend/investigator
go test -count=1 -v ./internal/ops -run '^TestReadiness'
```

### 并发检查怎样保留每一份证据

我们让 100 个模拟检查各等待 1 秒，固定目标并发上限为 10。[同一个测试](../../backend/investigator/internal/ops/batch_test.go)先后跑过三版实现，虚拟时钟给出了下面的结果。

| 实现 | 同时检查的峰值 | 模拟耗时 |
|---|---:|---:|
| 逐个调用 | 1 | 100 秒 |
| 每个实例启动一个 Goroutine，只用 WaitGroup 等待 | 100 | 1 秒 |
| 10 个固定工作协程从 Channel 领取任务 | 10 | 10 秒 |

WaitGroup 可以判断工作是否全部结束。限制同时发出的请求数，还需要控制有多少个工作协程可以领取任务。当前[批量检查](../../backend/investigator/internal/ops/batch.go)在单个服务内按清单顺序分配结果位置。某一项提前返回或单独超时，都不会改变其他项的身份与位置。

取消测试暴露了一个细节。假设第一个实例已经就绪，第二个正在等待响应，第三个尚未开始。此时撤销调查，结果分别保留 `ready`、`unknown / probe_canceled` 和 `unknown / not_started`。整批返回取消错误。这样值班人能区分实际发出的探测和没来得及执行的检查。

批次结束时还要用同一个时间点复核样本有效性。最早返回的实例可能曾经就绪，却已经不能为现在的容量提供证据。详见[第三课的本机 HTTP 实验](../../backend/investigator/lessons/concurrency/main.go)及[课程说明](../../backend/investigator/README.md)。

### 计数准确后，还要判断证据是否完整

在[第四课](../../backend/investigator/lessons/aggregation/main.go)中，两个协程从 7 开始，分别执行原子读取、加一、原子写入。让两次读取都先发生，结果就稳定地停在 8。用互斥锁保护整个更新，或用 `atomic.Int64.Add(1)` 一步完成更新，都能避免覆盖。这也说明测试要同时检查数据竞争和最终数值。

检查期间若要展示实时进度，独立计数可以用 Atomic。要同时维护当前并发数和历史峰值，可以像[第三课](../../backend/investigator/lessons/concurrency/main.go)那样用同一把 Mutex 保护它们。生成最终报告时，工作池已经等到所有写入结束，[汇总函数](../../backend/investigator/internal/ops/summary.go)可以由单个协程直接遍历。

回到商城的三个实例。前两个就绪，第三个在摘流时，计数为 `ready=2`、`observed=3`，服务副本处于 `degraded`。第三个超时时，仍然有两个实例确认就绪，但 `observed=2`，缺失名单中会保留 `api-03`，健康结论为 `unknown`。如果前两个明确未就绪，第三个缺测，即使第三个就绪也不够两个，此时可以确定为 `unhealthy`。

汇总按同一服务的预期 ID 逐条核对，重复报告不会增加容量，矛盾的报告会降为未知。调用方仍要在汇总之前隔离不同应用和服务。单服务的健康结论不能单独作为自动摘流的授权。

## 五、Agent 怎样使用清单

在 [L0 练习](../../backend/investigator/README.md)里，模型申请调用 `http_overview({})`。参数是空对象，工具仍然可以精确查询商城。关键在于宿主程序要提前确定这次调查的作用范围（Scope）。

1. 人选择 `demo/shop`，宿主根据当前身份检查访问权限。
2. 宿主从授权清单中找到商城的默认 HTTP 服务 `api`，限定可查询的实例、相关网关、清单版本和时间窗。无权查看完整服务时，拒绝全服务汇总。
3. 模型只获得本次调查需要的摘要和可用工具。申请调用时，程序再校验参数和权限，按已绑定的范围读取数据。
4. 工具带回覆盖情况和证据。人可以通过 CLI 查看同一份结果，模型可以据此提出下一步检查建议。

回到开头的例子，一份能让人接手的调查摘要可以写成这样。

> 商城 API 预期有 3 个实例。本轮确认 api-01 和 api-02 已就绪，未收到 api-03 的观测。建议先核对 api-03 的采集通道和最后一次成功采样时间。当前证据不足以确认三个实例都已恢复。

这段摘要同时交代了确认过的事实、缺少的证据和下一步检查。即便模型退出，值班人也知道该从哪里继续。
