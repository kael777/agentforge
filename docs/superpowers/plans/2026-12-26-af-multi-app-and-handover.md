# 计划二 · Step 10～17 多网关、多应用与人工接管（Implementation Plan）

> **执行约定**　2026-12-26 设计基线。按单元逐个演练，可用 `superpowers:executing-plans` 准备当次参考实现。延续先示范、再重写、再做中断实验的 C 模式。后续有明确实验环境和操作范围后才能开始主机实验，本轮无部署。

**目标**　从单机双站点逐步扩展到 N 个 Nginx 网关、M 个应用、每个应用多个服务及每个服务多个实例。一个商城实例滚动更新时，剩余实例继续服务，博客路由不受影响。拔掉 AI、断开客户端或关闭管理工具时，人类能验证现场并完成接管。

**架构**　沿用 [Step 9 查询接口](2026-12-26-af-cli-and-agent.md)。先在本地演练故障，再用专用身份通过受限通道读取主机，最后加入写操作。服务器执行器独立于模型、客户端和业务栈，宿主机 Nginx 统一处理域名、TLS、静态文件和反向代理。

**技术栈**　Go、Linux、systemd、Docker Compose、Nginx、结构化任务记录、合成流量与故障注入。第一阶段无需 Kubernetes、通用远程 Shell 工具、常驻 Web 管理端或分布式队列。

**依据**　[产品定位与端口表](../../agentforge-cli.md)、[AI 运维指南第 2、14、15 节](../../AI自动化部署与运维指南.md)、[Step 8 回滚与备份验证](../../logs/step-08-reliability.md)、[当前发布脚本](../../../devops/scripts/agentforge-release)、[当前 API 单元](../../../devops/systemd/agentforge-api.service)。

## 一、全局约束

- 旧 systemd 应用保留原制品和回滚路径。新 Compose 仅在隔离主机验证。真实主机、密钥、备份、DNS、证书、告警、SSH 配置、现有发布 Tag 与生产数据库都在范围之外。
- 先做 `demo` 模拟，再在 `lab` 验证单机和跨主机两种布置。只用专用实验网络、测试域名、测试证书和合成数据库。不得通过现网探测、真实流量或生产环境文件补齐实验参数。
- 目标 `lab/shop` 的前半段为环境 ID。主机只表示部署位置，网关、实例和应用的 ID 分开。每个变更必须有授权人、目标、操作、版本、计划摘要、有效期和幂等键。写入的实际执行范围在主机侧校验。模型仅能请求查询和生成提案。正常写操作、审批与应急入口分别授权。
- 源码路径默认相对 `backend/investigator/`。`devops/`、`docs/`、`backend/api/`、`backend/ws/`、`.github/` 为仓库根路径。所有 `af` 命令均为设计示例。先跑失败用例，再写最小实现，最后在规定的隔离级别复测。

## 二、评审重点

| 失败情况 | 必须满足的行为 | 验收 |
|---|---|---|
| 客户端断线，执行器仍在发布 | 原任务继续按已批准计划走到合法状态，重复请求返回相同 ID | 10、15 |
| 已切流但还没持久化完成事件 | 状态为 unknown，核对真实入口及进程后决定，不能盲重放 | 10、16 |
| 两个站点共用 Nginx，语法通过但域名路由错误 | 检验两个站点的应用标识、API 和 WS，恢复上一份配置并复测 | 12、14、16 |
| HALT 后旧执行器重新联网 | 旧授权失效，下一次写操作被执行端拒绝。迁移中不强杀、不抢锁 | 10、15、16 |
| 应用版本可回切，数据库可能已变 | 查迁移记录和向后兼容性，未知即停，不自动恢复整库 | 13、15、16 |
| 网关 B 未完成摘流，或摘除后低于最小可用数 | 保持原实例运行，拒绝替换，展示仍有风险的网关和受影响应用 | 13～16 |

### Inventory

以下是离线教学清单 v2，供 Step 9 读样本和 Step 11 实现校验。ID、域名、端口均为合成值。省略主机连接信息、真实网络地址、证书及任何凭据，不能用于部署。`demo` 永远不得解析为网络连接。`revision` 标记拓扑版本，`schema_version` 标记格式版本。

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
      "id": "shop", "default_http_service": "api",
      "services": [
        {"id": "api", "type": "api", "protocol": "http", "min_ready": 2, "instances": [
          {"id": "api-01", "host": "node-a", "endpoints": [{"name": "business", "protocol": "http", "port": 15555}]},
          {"id": "api-02", "host": "node-b", "endpoints": [{"name": "business", "protocol": "http", "port": 15555}]},
          {"id": "api-03", "host": "node-c", "endpoints": [{"name": "business", "protocol": "http", "port": 15555}]}
        ]},
        {"id": "catalog", "type": "api", "protocol": "http", "min_ready": 1, "instances": [
          {"id": "catalog-01", "host": "node-b", "endpoints": [{"name": "business", "protocol": "http", "port": 15556}]}
        ]},
        {"id": "ws", "type": "realtime", "protocol": "websocket", "min_ready": 1, "instances": [
          {"id": "ws-01", "host": "node-a", "endpoints": [{"name": "business", "protocol": "websocket", "port": 18090}]}
        ]}
      ]
    },
    {
      "id": "blog", "default_http_service": "api",
      "services": [
        {"id": "api", "type": "api", "protocol": "http", "min_ready": 1, "instances": [
          {"id": "api-01", "host": "node-a", "endpoints": [{"name": "business", "protocol": "http", "port": 25555}]}
        ]},
        {"id": "ws", "type": "realtime", "protocol": "websocket", "min_ready": 1, "instances": [
          {"id": "ws-01", "host": "node-a", "endpoints": [{"name": "business", "protocol": "websocket", "port": 28090}]}
        ]}
      ]
    }
  ],
  "sites": [
    {
      "application": "shop", "domain": "shop.example.test", "gateways": ["gw-a", "gw-b"],
      "routes": [
        {"exact": "/healthz", "service": "api"},
        {"exact": "/ws", "service": "ws"},
        {"prefix": "/api/catalog/", "service": "catalog"},
        {"prefix": "/api/", "service": "api"},
        {"prefix": "/", "static": "shop-web"}
      ]
    },
    {
      "application": "blog", "domain": "blog.example.test", "gateways": ["gw-a"],
      "routes": [
        {"exact": "/healthz", "service": "api"},
        {"exact": "/ws", "service": "ws"},
        {"prefix": "/api/", "service": "api"},
        {"prefix": "/", "static": "blog-web"}
      ]
    }
  ]
}
```

**如何读清单**

清单 v2 增加服务的 `type` 和 `protocol`，将原先实例上的 `port` 移入 `endpoints`。服务路由只选协议匹配的 `business` 端点。`default_http_service` 只能引用业务协议为 `http` 的服务。`protocol: "none"` 表示没有业务入口，仍可配置独立的指标或管理端点。详见[开发日志中的 Worker 示例](../../logs/step-09-tdd-inventory.md#endpoint)。这里的版本只针对离线教学清单，CLI 输出和已有运维脚本的格式保持不变。

1. 目标 `demo/shop` 经 `sites` 关联到两台网关。先执行固定安全规则，再按域名、精确路径和最长前缀匹配。`/api/catalog/42` 只进 `catalog`。清单里的 `static` 是当前应用的制品引用，不接受任意文件路径。路由和 `default_http_service` 只在本应用服务表内解析。未知域名、歧义或无上游不能回退到另一个应用。
2. 实例键由环境、应用、服务、实例四段组成。清单的 `host` 决定放置，网关到该主机的可达地址、运行引用与授权由独立可信配置提供。`min_ready` 是计划主动摘除后仍需可用的实例下限，另需验证剩余容量。清单不含自动调度规则。
3. 观测另存 `revision / observed_at / gateway / route / loaded_digest / observed_members` 和 `instance / host / runtime / version / live / ready / inflight`。同一副本出现在两个网关的上游表里仍只算一份容量。只读状态不能覆盖期望清单。观测过期、冲突或只有文件摘要时，生效状态标未知。
4. 网关的期望配置由它负责的站点集合生成。gw-a 有两个站点，gw-b 只有一个，整机摘要自然不同。分别比较各自的期望和生效摘要，对共有路由再比较服务、成员和制品版本。`af topology demo/shop` 仅返回授权的商城子图，不泄露同机博客信息。

## 三、现有仓库可以复用多少

| 当前位置 | 直接利用 | 必须处理的差异 |
|---|---|---|
| [服务清单示例](../../../devops/services.example.json) | 单机实例、unit、管理地址和探针 | 保持旧格式兼容。由显式映射补充环境、应用、服务、实例、主机和运行引用，拒绝跨站同名歧义，不能从模型拼接地址 |
| [现有发布流程](../../../devops/scripts/agentforge-release) | 制品校验、旧版本、current 软链、日志、互斥锁、健康失败回滚 | 当前要求 root，默认使用单套路径、服务名及锁。`--dry-run` 也会准备目录、暂存并可能下载。禁止将其当作纯预览或原样暴露给 Agent |
| [API systemd](../../../devops/systemd/agentforge-api.service) | 现有服务健康、重启及进程托管经验 | `ExecStartPre` 和发布脚本都涉及 migrate。现有启动路径先只读接入，写入前厘清迁移所有者。`current` 只表示文件指向，不能证明进程版本或实际流量 |
| [开发 Compose](../../../devops/docker/docker-compose.yml) | 两个 Go 构建上下文、一次性迁移、依赖和健康探针 | 使用开发密钥、固定端口、开发 Origin，API/WS 映射未指定回环 IP，没有 web 服务。独立编写实验配置，禁止照搬 |
| [服务器 Compose](../../../devops/docker/server/docker-compose.yml) | 数据组件、密钥文件、保留数据卷 | 主要是 MySQL 与可选 Redis。容器里的 `127.0.0.1` 不能代表宿主机数据库。实验用同项目专用数据网络，数据库用服务名访问 |
| [前端镜像](../../../devops/docker/web.Dockerfile) 与 [Nginx](../../../devops/nginx/agentforge.conf) | 静态 SPA、反代、安全头、管理路由拒绝、WS 不记票据 | 静态容器可选。现有 `agentforge_api`、`agentforge_ws` 两个上游名和目录不能直接复制。现有模板只展示 HTTP 入口，实验要补 TLS 验证 |
| [CI](../../../.github/workflows/ci.yml) 与 [Release](../../../.github/workflows/release.yml) | 多模块测试、现有系统包和校验产物 | CI 的 Compose 构建不能证明两站启动、前端镜像、路由或回滚成功。正式制品仍是二进制和静态包。容器镜像交付另行验证，保留原流程 |

## 四、Step 10 · 先在没有服务器的情况下学会接管

**案例**　商城从 v1.5.1 更新至 v1.5.2。执行器记录“开始切换”后失去联系。你分别拿到旧版仍接流量、新版已接流量、证据互相矛盾三组数据。哪一种可以继续，哪一种必须停止？

**文件与接口**　新增 `internal/runstate/{types,transition,reconcile,store}.go`、`internal/cli/{runs,inspect,halt,takeover,resume}.go` 和 `testdata/handover/*.json`。核心为 `Reconcile(record Record, observed Observation) Decision`，先做无副作用纯函数。演练写入只作用于测试临时目录。模拟通过不能证明远程停机能力。

| 命令 | 必须输出的关键信息 |
|---|---|
| `af runs demo/shop` | run ID、发起人、当前执行器、最后更新时间、阶段、是否允许继续 |
| `af inspect demo/run-017` | 旧版与目标版、执行记录、实际流量指向、数据库状态、资源锁、未完成事项、下一条安全检查 |
| `af halt demo/shop` | 停止接收新自动变更，显示已阻止和仍在运行的动作 |
| `af takeover demo/shop` | 核实原执行者已停写、锁已移交、权限已更新。条件缺失时返回等待原因 |
| `af resume demo/run-017` | 只从已核实的检查点继续，先验证授权范围及计划有效性 |

- [ ] 写 `TestClientGoneWorkerAlive`、`TestSwitchWithoutCommitEvent`、`TestUnknownMigrationBlocksResume`。事件状态与现场状态分开，失去心跳只能标记未知。没有权威观测时禁止自动重试和恢复。
- [ ] 实现任务阶段 `planned → approved → running → verifying → succeeded`，分支包括 `paused`、`needs_review`、`rolled_back`、`failed`、`cancelled`。HALT 属于资源控制状态，独立于某一任务。已回滚不等于发布成功。
- [ ] 每个变更动作先持久化意图，执行后验证现实，再提交结果。保存 `plan.json`、`before.json`、`events.jsonl`、`state.json`。快照可从事件重建，末行截断时识别最后完整事件并标记待核实。不可持久化时拒绝新写入。
- [ ] 执行 `go test -count=1 -v ./internal/runstate ./internal/cli`。核对三种现场数据给出三条不同建议，重启模拟器后仍能查到同一任务。建议提交 `feat(af): rehearse operator takeover from persisted runs`。

**与 Agent 课程的关系**　L8 的会话历史可以丢弃，服务器上的变更状态必须能独立恢复。L9 的回放只读，`resume` 是一次需要重新授权检查的写入请求。

## 五、Step 11 · 隔离环境只读接入

**文件与接口**　新增 `cmd/af-exec/main.go`、`internal/transport/{protocol,ssh}.go`、`internal/runtime/{systemd,compose}.go`、`internal/cli/doctor.go`、`devops/lab/inventory.example.json`、`docs/runbooks/af-recovery.md`。协议先支持 `status`、`inspect` 和有界日志摘要，复用 `ops.StatusReader`。执行端不初始化模型，不提供通用 `exec(command)` 接口。

- [ ] 写 `TestTargetMismatchRejectsRead`、`TestUnexpectedProtocolField`、`TestNoCredentialInOutput` 和 `TestDoctorStaysReadOnly`。先用内存通道和保存好的 systemd、Compose 输出模拟缺字段、退出状态及连接失败。
- [ ] 在 `internal/inventory/{types,validate,resolve}.go` 实现上方清单。`Resolve(target ops.Target, selector ops.Selector) (ops.Scope, error)` 先核对身份有权查看的应用及子资源，再解析授权清单中的实例、网关和绑定。未知目标、重复 ID、悬空引用、跨应用服务、空池、无效默认服务、非法最小可用数和重复路由均拒绝。`TestSharedHostIsolation`、`TestGatewaySubset`、`TestInvalidReference` 验证读路径。仅允许配置中的 unit、Compose 项目、探针和日志，拒绝模型传入主机地址或命令。
- [ ] `af hosts lab`、`af apps lab` 只列允许的对象，`af topology lab/shop` 展开授权关联。`af doctor lab/shop` 按主机合并请求，限制同时连接数、每机时限与总时限。`TestHostTimeoutKeepsOtherResults` 让 node-b 超时，保留其余结果及缺口，返回 partial。`TestObservationRevisionMismatch` 拦截查询中途拓扑变更，禁止把两版结果合并成一次完整观测。
- [ ] 先实现 systemd 读适配器，再做 Compose。`doctor` 分开检查进程、依赖就绪、入口和业务请求。管理探针缺失必须报告未知。读取容器清单时包含已退出实例，不能把“没出现在运行列表”解释为从未部署。参见 [Compose ps](https://docs.docker.com/reference/cli/docker/compose/ps/)。
- [ ] 有独立实验机后，用受限命令通道、固定主机身份、专门的只读账号与测试凭据验证。工作站保留人类独立登录与备用控制台。服务器拒绝任意命令、隧道与未授权身份，受控执行器不可由 Agent 修改。参考 [OpenSSH 密钥限制](https://man.openbsd.org/sshd.8)。不向 Agent 暴露 Docker socket 或把它加入特权 [docker 组](https://docs.docker.com/engine/install/linux-postinstall/)。
- [ ] 执行 `go test ./internal/inventory ./internal/transport ./internal/runtime ./internal/cli`。断开模型和模拟网络后仍能查询已保存记录，显示采集时间与过期标志，不能把缓存伪装成实时状态。SSH 读失败时不得自动换身份。建议提交 `feat(af): read lab workloads through a restricted adapter`。

## 六、Step 12 · 一台主机、两套应用、一个 Nginx

Step 12～14 先用手动实验验证运行和回退，`af` 只查状态、做检查与生成差异。Step 15 才引入审批后执行变更。

### 12.1 定义站点清单与发布单元

取 [v2 清单](#inventory) 的单机变体。环境为 `lab`，网关只有 `gw-a`，所有实例与网关同在一台实验机。两站均指向该网关，先省去合成的 `catalog` 服务和路由。每站只有一个 API 和一个 WS，`min_ready` 都为 1。此阶段仅做有维护窗口的手动实验，不能做要求无中断的滚动发布。

**文件**　扩展 `internal/inventory/{sites,validate,validate_test}.go`、`devops/lab/compose.app.yml` 和 `devops/lab/README.md`。站点 ID 只接受固定格式，目录、上游名、项目名从规范化 ID 派生，生成后再全局检查碰撞。所有权冲突直接拒绝，禁止覆盖已有站点。

- [ ] `TestDuplicateDomain`、`TestCrossRolePortCollision`、`TestConflictingUpstreams`、`TestRejectForeignRoot`。对域名大小写、端口跨 API/WS 重复、路径穿越、规范化后同名和已被非托管服务占用的资源做负例。运行 `go test ./internal/inventory`。
- [ ] 每套应用独立 Compose 项目、网络、命名卷、数据库账号、JWT 和 WS 票据密钥，禁止固定全局 `container_name`。WS 不进数据网络、不挂数据库凭据。迁移与 API 通过本应用网络访问专用测试库。现有独立数据库保留原位置。参见 [Compose 项目名](https://docs.docker.com/compose/how-tos/project-name/)与[网络](https://docs.docker.com/compose/how-tos/networking/)。
- [ ] 商城 API 映射 `127.0.0.1:15555:55555`、WS 映射 `127.0.0.1:18090:8090`，博客使用 25555/28090。管理端口默认不发布，不加入反代。首版管理探针从同容器回环执行固定的只读探测。若需外部采集，单独评审专用管理网络。按 [Docker 端口发布文档](https://docs.docker.com/engine/network/port-publishing/) 核对版本与路由，尤其旧版的二层网络例外。从外部测试节点验证无法绕过入口。
- [ ] 在 `backend/api/internal/config`、`backend/ws/internal/config` 增加仅供新路径使用的文件型密钥配置及冲突测试，保留现有环境变量兼容。当前代码读 `DATABASE_DSN`、`JWT_SECRET`、`WS_TICKET_SECRET`，仅挂载 [Compose secrets](https://docs.docker.com/compose/how-tos/use-secrets/) 不会自动生效。`cmd/migrate` 目前加载完整 API 配置，单独拆最小迁移配置，禁止为迁移进程额外分发签名密钥。
- [ ] 每套 API 和 WS 共享本套短期票据密钥，JWT 与票据使用不同密钥，套间互不复用。精确白名单 `HTTP_ALLOWED_ORIGINS`、`WS_ALLOWED_ORIGINS` 和实际代理来源，测试代理后的客户端地址与限流。禁止直接信任任意转发头。
- [ ] 底层运行先手工演练，确认可用原生 Compose 和 Nginx 操作。用实验配置分别生成两套解析结果，检查端口、镜像、卷与网络。只给测试断言读取，不在日志里打印完整配置。建议提交 `feat(lab): isolate two compose applications`。

### 12.2 从一份模板生成两个虚拟主机

**文件**　新增 `devops/nginx/templates/site.conf.tmpl`、`internal/proxy/{render,check,render_test}.go`、`devops/lab/tests/test_sites.py`。保留现有 `agentforge.conf` 及面板兼容设置。首个实验在临时 Linux 环境测试完整 HTTP/TLS 配置，现网全局配置不纳入托管。

| 配置位置 | shop 示例 | blog 示例 |
|---|---|---|
| 独立站点文件 | `af-shop.conf` | `af-blog.conf` |
| server_name | `shop.example.test` | `blog.example.test` |
| API upstream | `af_shop_api` | `af_blog_api` |
| WS upstream | `af_shop_ws` | `af_blog_ws` |
| 静态根目录 | `/srv/apps/shop/current/web/dist` | `/srv/apps/blog/current/web/dist` |
| 证书与访问日志 | 商城单独引用 | 博客单独引用 |

- [ ] `TestRenderTwoSites`、`TestRejectUnexpectedDirective`。只允许白名单字段，禁止把模型生成的整段配置直接交给 Nginx。每站保留 SPA 回退、哈希资源缓存、缺失资源 404、安全头、WS Upgrade、长连超时和票据不入访问日志。拒绝外部请求 `/readyz`、`/metrics`、`/version`。参考 [WebSocket 代理](https://nginx.org/en/docs/http/websocket.html)。
- [ ] `af nginx diff lab/shop` 只渲染候选差异，`af nginx test lab/shop` 用完整候选配置做检查，禁止写正式目录。域名冲突、端口冲突、未知 Host、SNI 不匹配单独测试，不能只依赖 [nginx -t](https://nginx.org/en/docs/switches.html) 的成功退出。
- [ ] 变更入口由独立操作和审批控制。持有主机级入口锁，复核当前版本与配置摘要。保存上一份配置，再替换本应用文件并对最终完整配置复检。通过后[平滑重载](https://nginx.org/en/docs/control.html)。若验证失败，恢复本次改动前的文件，复检和重载，再检查全部站点。恢复失败停止并移交。
- [ ] 用真实测试证书校验域名和 SNI，确保两个域名分别返回自己的静态标识。API 使用各自预置的合成账户或记录核对归属，不能只看 200。分别建立 WS，跨域 Origin 或跨应用票据必须失败。接着故意把商城指向博客，确认语法通过时业务测试仍能识别误路由。
- [ ] 执行 `go test ./internal/proxy`，在隔离实验环境运行仓库根 `python devops/lab/tests/test_sites.py`。换商城旧版与新版，博客的内容、API 归属、WS 重连均保持正确。故障后保留脱敏证据。建议提交 `feat(lab): verify shared nginx routing per site`。

### 12.3 构建与版本切换

- [ ] 每版生成单独清单，记录应用标识、提交、API 与 WS 镜像不可变摘要、前端包校验值、配置版本、迁移版本与回滚兼容性。先用本地镜像与测试制品，后续再另行授权镜像仓库和签发流程。切换前验证可信来源，不能仅信任随包下载的校验文件。
- [ ] 前端用同源相对路径，独立发布目录加 current 指针。将带哈希资源按应用隔离并保留旧版资源的可访问路径，避免刚打开的旧页面切换后再请求旧 chunk 得到 404。回滚也要验证旧资源与当前 API 契约。
- [ ] 第一版每个站点固定一组回环端口，允许实验中更换目标容器短暂中断，先记录时长。固定端口不能同时运行两个同端口版本。若需要无中断切换，再专门设计双槽位、两套端口、流量切换和连接排空。升级中另一站点不可受到影响。

## 七、Step 13 · 一个网关，一个服务的三个 API 实例

**先做离线判定。** 在 `internal/proxy/{pool,capacity,pool_test}.go` 实现 `CanDrain(pool Pool, id InstanceID, obs Observations) Decision`。只有观测完整且每个受影响入口摘流后都达到最低就绪数和容量预算，才能继续。然后在 `devops/lab/tests/test_pool.py` 验证真实分流。练习全程使用测试身份和合成请求。

- [ ] `TestReplicasAreNotServices`、`TestMinReadyAfterDrain`、`TestUnknownMemberBlocksDrain`。从商城的 `api` 池中减去一个，三台就绪可以剩两台。若另一台已故障，拒绝继续。博客的 API 和商城的 catalog 均不能补数。执行 `go test -count=1 -v ./internal/proxy`。
- [ ] 为每个应用服务渲染唯一 [Nginx upstream](https://nginx.org/en/docs/http/ngx_http_upstream_module.html)，初期等权轮询。保留 /api/ 的原始路径。配置连接与响应时限、失败判定与有限重试。禁止自动重放已发送的非幂等写请求，按[反代重试规则](https://nginx.org/en/docs/http/ngx_http_proxy_module.html#proxy_next_upstream)验证失败路径。被动失败统计不能代替独立就绪探测，单成员服务另测。
- [ ] 每台主机独立管理运行单元。跨机使用受限私网地址，只放行指定网关到业务端口，按信任边界验证传输保护。管理接口仅在受控通道读取。验证网关可达、无关主机不可达和无法从公网直连。Compose 的单机项目网络不作为跨机地址簿。
- [ ] 实验从一个网关、两个应用开始，商城 API 逐个增加至三个，显式给定位置。用多轮合成请求从测试端追踪实际命中的实例，覆盖三个成员、摘除一台、剩余可用、恢复入池。断开一个实例时保留对另一个应用的独立探测。只验分流和容量，不假设少量请求必定均分。运行仓库根 `python devops/lab/tests/test_pool.py`。
- [ ] 对照 `af upstreams --service api lab/shop` 的期望、就绪与实际流量，核实状态没有混淆。将单网关与跨主机结果、本次未验证项分开记录。建议提交 `feat(lab): verify one API pool across explicit hosts`。

### 多实例启用前的业务检查

| 要验证的地方 | 原有约束 | 必须通过的反例 |
|---|---|---|
| [认证限流](../../../backend/api/internal/server/middleware.go)与[可信代理](../../../backend/api/internal/server/server.go) | 限流是进程级的。网关链变化可能改变客户端地址 | 同一来源轮流访问三个副本不能放大限额。实现共享的应用级计数，核对代理链各跳对转发头的处理，测试伪造来源和共享存储故障时的明确策略 |
| [API 配置](../../../backend/api/internal/config/config.go) | 每实例有自己的数据库连接池和签名配置 | 两个副本互认同应用令牌，跨应用失败。求和所有现存与更新期间重叠的连接上限，加迁移、运维和其他消费者预留，超出数据库容量拒绝扩容 |
| 数据库与版本 | 多个副本连接本应用同一逻辑库，不能各自迁移 | 迁移由受控任务单独执行，滚动期间新旧 API 都能读写。不可兼容时改走维护窗口，禁止自动降级数据库 |
| [WS 票据](../../../backend/ws/internal/ticket/ticket.go)与[Hub](../../../backend/ws/internal/realtime/hub.go) | 票据消费、连接限额、主题订阅都在进程内 | 先保持每应用单 WS。从任一 API 发票，经任一已绑定网关连接同一 WS，重复消费和跨应用票据均拒绝。多 WS 需另验跨实例原子消费、共享配额、消息分发、断线重连和排空，粘性会话不能代替这些检查 |

## 八、Step 14 · 多个网关的路由一致性

**文件**　在 `internal/proxy/{render,compare,rollout}.go` 增加 `CompareGateway(expected Config, observed Snapshot) Diff`，在 `devops/lab/tests/test_gateways.py` 对照清单验证入口。外部负载均衡器按域名选择健康网关，实验使用独立测试入口并记录其实际成员。首版不写外部负载均衡器、DNS 或云平台配置。

- [ ] `TestPerGatewayProjection`、`TestSharedRouteDrift`、`TestGatewayMissingBlocksChange`。对照 [v2 清单](#inventory)，gw-b 不包含博客是正确结果。故意让它漏掉商城一个 API，必须报差异。用 `go test -count=1 ./internal/inventory ./internal/proxy` 复测。
- [ ] 每个网关保存清单修订号、候选配置、应用清单摘要、上一版和受影响站点。准备所有网关需要的证书引用和静态资源，先分发哈希资源再切 HTML。按应用保留旧资源，模拟旧页面经另一入口获取旧 chunk。用完整候选配置做语法和路由检查。只处理托管文件。
- [ ] 一次处理一个网关。先核对其他入口容量及该网关独有站点的中断风险，再按锁协议替换、复检、重载。逐个直连测试入口并保留正确域名与 SNI，核实已加载的版本、上游实际命中、WS、静态标识以及其他托管站点。还要经外部入口复测。仅有文件摘要或 `nginx -t` 成功时，不能认定已生效。
- [ ] gw-a 成功、gw-b 失败时记录各自检查点，暂停实例变更。只在原审批、基线和锁仍有效时恢复已改动部分，逐台核实恢复结果。若存在外部改动、路由状态未知或恢复失败，停在 `needs_review`。禁止用过时整机配置覆盖其他应用。
- [ ] 实验中让 gw-b 失联，确认入口能摘除并测量切换时间和失败请求数。恢复后先复核配置再接流量。反向停 gw-a 时，明确博客会中断，商城仍可经过 gw-b。用 `python devops/lab/tests/test_gateways.py` 留存逐入口结果。无健康入口设施时该项保留未测。建议提交 `feat(lab): compare gateway routes and rehearse failover`。

## 九、Step 15 · 人审批，服务器独立执行

**文件**　新增 `internal/change/{plan,approve,apply,rollback}.go`、`internal/worker/{run,lock,halt,checkpoint}.go`、`internal/cli/{plan,approve,apply,verify,rollback}.go`、`devops/lab/systemd/af-run@.service`。让 Step 10 的模拟接管命令调用受控执行器。每个实验环境先设一个独立协调端，保存全局计划、锁和任务事件。各主机执行器只接受绑定本机资源的步骤，保留本地日志。协调端不可达时停止新步骤，保留现场核查与独立应急通道。首版不做协调端自动选主。实验只开放 Compose 应用及其受控网关变更。保留 systemd 查询，后续单独验证其变更协议。

```text
af plan deploy --service api --version v1.5.3 lab/shop  # 创建计划，返回 run ID 和计划摘要
af plan drain --service api --instance api-02 lab/shop   # 独立摘流预览
af plan enable --service api --instance api-02 lab/shop  # 独立恢复预览
af inspect lab/run-017                      # 查看部署计划与证据
af approve lab/run-017                      # 人类独立身份批准具体计划
af apply lab/run-017                        # 提交一次，返回同一 run ID
af verify lab/run-017                       # 只读复核所有受影响实例和网关
af runs lab/shop                            # 另开终端跟踪
af plan rollback lab/run-017                # 人工回滚也生成计划并按权限复核
```

1. **预览**　校验授权范围与清单修订号，计算所有受影响的服务、实例、网关、数据库、其他共享站点及具体变更顺序。提案只展示有权查看的明细，越出权限时注明另需审批，禁止用共享网关绕过应用边界。读取当前版本、目标摘要、迁移风险、可用空间和冲突，展示准确差异、失败策略及回滚条件。仅创建计划记录，不下载、停服或切流。不得直接调用现有脚本的 dry-run。
2. **审批**　可信人类身份批准目标、计划摘要、旧状态、有效期以及是否允许条件式自动回滚。Agent 不能批准自己的计划。入口、防火墙、数据库迁移必须独立确认。首版无删除卷、改 SSH 或清空数据库入口。
3. **提交**　协调端的 `Submit(ctx, plan, idempotencyKey) (RunID, error)` 先落盘再确认。相同键和内容取得原 ID，内容不同拒绝。客户端超时先查原任务。服务器由独立服务接手，后续生命周期与连接分开。只用可信模板、固定参数和托管目录，拒绝自定义挂载、特权容器、宿主 socket 和任意 Compose 文件。
4. **执行**　按完整资源键排序，获取涉及的网关、应用、服务池、实例和数据库锁。普通更新不持有无关站点锁。每步副作用前核对暂停标志、执行权、截止时间与实际状态。每次转移执行权时，协调端递增资源的授权序号。实际写入端持久化并核对当前序号，只允许当前持有者写入。旧序号、失联或无法确认所有权时拒绝新写入。按下方顺序滚动替换选中的服务，其他服务保持原版本。单副本 WS 和没有余量的服务必须单独安排停机窗口。保留旧版与回滚证据，清理独立安排。
5. **失败**　若任务仍有权限、数据库向后兼容、旧版可用且已批准自动回滚，才允许回切镜像及静态目录，必要时恢复入口，最后复测。首次发布、迁移状态未知、不可逆变更、回切本身失败均进入 `needs_review`。不得把恢复应用版本等同于撤销迁移。

### 滚动发布一台 API 的检查点

1. **核对基线**　锁内重新读取清单、现场版本、所有网关的成员、剩余负载与数据库状态。与已批准的预期步骤不一致则停止。由唯一迁移执行者按数据库标识和目标迁移版本核对记录，已完成则跳过，未知时先查证，严禁所有副本各跑一遍。
2. **先摘流**　计算包含该实例的全部入口，逐台从可选上游移除，按 Step 14 复核。等待旧 worker 退出或证明不再向该实例发新请求，并等待在途请求结束。[平滑重载](https://nginx.org/en/docs/control.html) 后旧连接可能仍在。任一入口缺确认、排空超时或容量不足，都保留旧进程并停止。
3. **替换与试流**　只替换这一台，核对镜像、配置、就绪与合成业务请求，再逐网关恢复成员。观察错误率、延迟和请求量，时间窗与阈值写入计划。样本不足不能算通过。所有入口确认后才动下一台。最后复核应用版本、兼容静态包和其他站点。
4. **增加或减少实例**　同样先生成计划。增加时人指定新 ID、主机和端口，先就绪再入池。减少时先摘流、排空再停机，最后核对修订号和成员。不支持只给数量让控制端猜位置。任何失败都要列出哪些网关和实例实际改变过。

- [ ] `TestDrainAllGatewaysBeforeStop`、`TestNoSecondReplicaOnProbeFailure`、`TestMigrateOncePerDatabase`、`TestNoTrafficBlocksAdvance`。由模拟器记录每步调用顺序，漏一个网关时停机次数必须为 0。加入执行器断线后重连，已有动作不能重复执行。
- [ ] `TestVerifyIsReadOnly`、`TestMixedGatewayVersionsFailVerify`。显式核查只能读取计划和现场，输出每个对象的预期与实际版本、可用数、流量和未知项。缺少一个网关的观测时不能标记成功。
- [ ] `TestPlanOnlyNoMutation`、`TestStaleApproval`、`TestConcurrentSubmit`。相同请求并发提交只产生一个执行者，批准后修改镜像、目标或配置，申请必须失效。
- [ ] `TestDisconnectAfterAccept`、`TestOldWorkerCannotWrite`、`TestRollbackNeedsCompatibility`、`TestNoHistoryRequiresHuman`。模拟断线、旧执行者重连、迁移结果未知和首次失败。由实际写入入口验证任务归属。不能给旧工作进程保留绕开控制的特权通道。
- [ ] 执行 `go test -race ./internal/change ./internal/worker ./internal/runstate`。只在临时 Linux 实验环境执行实际中断。必须看到两条不同证据，即客户端确已退出，主机任务到达明确终态或安全检查点。建议提交 `feat(af): execute approved changes independently of the client`。

## 十、Step 16 · 切断 AI，练习人工接管

**文件**　补齐 `docs/runbooks/af-recovery.md`，新增 `devops/lab/tests/test_handover.py` 和 `docs/logs/step-16-handover.md`。每个应用的手册要有服务器外副本，列出可信配置位置、上个版本、原生读命令、数据兼容要求、应急登录与恢复验证。手册中不得存放凭据。

### 实际交接顺序

1. 人通过独立身份读取 `af runs lab/shop` 和 `af inspect lab/run-017`。判断任务仍在运行、已经结束或状态未知。无法确认时优先防止第二次操作。
2. 必要时 `af halt lab/shop`。立即禁止新自动写入，取消未启动的自动步骤，明确列出已在执行的操作。触及共享入口时也要覆盖相关资源。保留只读查询、审计与必要的控制动作。主机端检查必须覆盖所有变更入口，文档中写有 HALT 不代表已经生效。
3. 等待安全暂停，检查迁移、进程、锁和在途动作。`af takeover lab/shop` 只有在旧执行者不能继续写、授权已转移且资源锁可安全交接后才成功。锁过期不代表没有工作进程。不可中断操作需等待核实，严禁靠删锁接管。
4. 现场分别确认实际运行镜像、对外流量、前端版本和数据库迁移状态。按验证结果继续、发起经批准的回滚，或只读观察。人在接管后走独立变更授权，恢复自动化还需另行确认，不因客户端重新启动而自动恢复。
5. CLI 损坏时按离线手册登录，先隔离自动化写入者。使用清单指定的项目和配置文件核对 `docker compose ps --all`、`systemctl status`、当前软链、入口健康与数据库迁移记录。人工变更也应遵守同一锁协议。无法确认排他写入时先停在观察阶段。SSH 不可用时走预先演练过的独立控制台。

### 必须演练的失败时点

| 注入点 | 预期证据 |
|---|---|
| 关闭模型、清空临时聊天上下文 | 人能查状态、最后一次变更、上版和待确认事项 |
| 已接受任务但客户端收不到回复 | 重连查询同一 ID，无二次迁移或发布 |
| 切流后、写完成事件前崩溃 | 先归为未知，核验实际流量后才允许下一步 |
| 发布中途发出 HALT，有迁移仍在执行 | 新自动写入为零，界面明确显示等待，禁止误报已接管 |
| 接管完成后旧执行器恢复 | 旧身份和旧授权序号都不能继续写，变更历史可追溯 |
| 新版不健康或旧版也无法恢复 | 已回滚与回滚失败分开记录，无法恢复时人工介入 |
| 移走实验 CLI、停掉实验控制进程 | 仍能凭标准配置、独立身份和原生命令核对两套应用 |
| 协调端失联或旧任务在网络恢复后继续下发 | 逐机核对最后接受的授权序号和已执行动作。未确认停写的节点列为未知，禁止接管成功或并行发布 |
| 网关一新一旧，api-02 正在排空 | 值班人查出每台网关的实际成员、旧连接和版本，禁止提前停进程 |
| 改商城路由误指向博客 | 自动发现串站并停止，恢复配置后两个域名分别验证 |

- [ ] 执行仓库根 `python devops/lab/tests/test_handover.py`。脚本必须拒绝非实验清单。每项保留脱敏事件、主机观测和计时，任何重复写入、跨站读取或未审变更都不通过。
- [ ] 建议目标为 30 秒内确认阻止新自动写入、1 分钟内查明上一变更、2 分钟内完成可安全移交的接管、5 分钟内恢复满足回滚条件的应用。起点为演练注入时刻，结束以实际验证为准。等待迁移或信息不足时如实记录，不能为满足时间目标跳过检查。
- [ ] 清空本次实验资源前确认站点归属并保留证据。复跑 Step 9 离线评测和现有运维回归。将手册交给一位没有聊天记录的操作者复演，结果与无法验证项分别记录。建议提交 `test(af): verify handover without agents or CLI`。

## 十一、Step 17 · 按证据选择扩展

- [ ] 外部客户端重复解析 CLI 时，尝试只读 MCP。用同一批越权与超时用例验证权限没有扩大。
- [ ] 排障经常缺少相关手册时，用脱敏资料验证 RAG。保留版本、出处和权限，比较检索前后的漏查与误判。
- [ ] 人工接管时经常选错网关才考虑 TUI，用 Step 16 同一批故障比较接管耗时和误操作。只有单 Agent 的评测暴露可分工的瓶颈才做多 Agent 对照。
- [ ] 每次只选一个实验，记录收益、成本和撤回方法。没有清晰收益就保留 CLI 和已有查询接口。

**到此为止仍未获得生产发布授权。** 后续评审实际备份恢复、演练证据、主机权限与故障责任人，再决定是否增加生产接入计划。未通过的应用继续走原有人工路径。
