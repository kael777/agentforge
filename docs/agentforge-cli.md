# AgentForge · AI 原生的 CLI 运维工具

> 当前可运行 [离线 CLI 与 L0～L2 练习](../backend/investigator/README.md)。`af` 支持 `inventory`、`status`、`check`、`metrics`、`drain --dry-run`、`audit`、`replay`，只读取合成样本与本地历史。下文其余命令、真实网关操作与远程执行器属于目标设计。

**目标**　日常用自然语言查故障、准备发布，人直接用终端查看和接管。即使模型、聊天记录、开发机或自制 CLI 不可用，值班人仍能独立确认线上状态并按手册恢复服务。

| 想了解什么 | 从哪里开始 |
|---|---|
| 第一次动手写哪几行，怎样通过测试 | [L0.5a 练习卡](superpowers/plans/2026-12-26-af-cli-and-agent.md#l05a) 和 [Agent 学习计划](superpowers/plans/2026-12-25-step-09-agent-engineering-learning.md) |
| 只读 CLI 如何演进为 Agent | [Step 9 实施计划](superpowers/plans/2026-12-26-af-cli-and-agent.md) 与 [归档复用和工具契约](superpowers/plans/2026-12-25-step-09-investigator.md) |
| 单机如何扩展到多个网关和 API 实例 | 本文第二、三节和 [Step 10～17 实施计划](superpowers/plans/2026-12-26-af-multi-app-and-handover.md) |
| 当前能运行哪些功能 | [项目入口](../README.md)、[已完成的开发记录](logs/README.md)和[验收台账](logs/verification.md) |

## 一、把运维能力和被管理的应用分开

假设隔离环境 `lab` 里有两个应用 `shop` 和 `blog`。二者都由当前模板生成，可以独立发版。平时在自己的电脑上说“商城更新后为什么登录失败”，紧急时可以不打开任何 AI 客户端，直接查 `lab/shop`。

```text
人类终端 ───────────────────┐
Codex / DeepSeek Harness ──┼─→ af 命令与版本化 JSON ─┐
内置调查 Agent ─────────────┘                       │
                                                     ▼
                               统一的身份、目标、权限和预算校验
                                      │              │
                            离线样本 / 只读查询    审批后的变更计划
                                      │              │
                                      ▼              ▼
                                查询结果与证据    主机执行器与任务记录
                                                     │
                                    systemd / Compose / 宿主机 Nginx

独立应急通道 · 人类专属身份 → 主机或云控制台 → 原生命令和离线手册
```

- **工作站**运行 `af`。人用表格，外部 Agent 调 `af … --json`。内置 Agent 直接调同一组 Go 接口，避免反复启动子进程。模型客户端只在显式调查时初始化。`status`、`runs`、`inspect`、`halt` 和 `takeover` 不需要模型、浏览器或业务数据库。
- **主机**在需要持久变更时运行受限执行器。关联身份来自可信认证通道，`--actor human` 或请求里的角色字段没有授权效力。外部 Agent 用单独的低权限身份。人工审批与应急身份不可被 Agent 进程读取或调用。两者运行在同一高权限用户下时，CLI 规则很容易被绕过。
- **被管理应用**沿用现有 Go API、WS 和 React 模板，作为第一批测试对象。业务应用全部停机时仍须能管理它们。`af` 自己不需要按站点部署一份 API、WS、React 或 MySQL。第一阶段不建常驻 Web 管理平台。
- **管理方式可换**。第一版对外提供 CLI 和 JSON，后续按需要加 MCP 或终端界面。接入其他 Agent 时可复用命令，也可更换模型。发布执行器不依赖特定模型或框架。

### `af` 的三种使用方式

```text
af status --json demo/shop                               # 普通程序直接读状态
af investigate --case login-5xx demo/shop "最近登录恢复了吗？"  # 内置 Agent 做调查
af inspect lab/run-017                                   # 人直接核验上一次变更
```

`demo` 只读合成数据。`lab` 专指未来创建的隔离实验环境，未配置时拒绝连接。标准输出的 JSON 包含版本、目标、数据来源、观察时间、状态与错误码，提示和调试信息走标准错误。目标必须显式指定，模糊匹配、未知环境或重名时停止，不猜测生产目标。

## 二、N 个 Nginx、M 个应用、每个服务若干实例

**从请求看关系。** 商城域名走一个带健康检查的外部负载均衡入口，博客域名只走网关 A。网关 A 同时服务两个应用，网关 B 只服务商城。商城的一条 API 请求经过其中一个网关，再落到一个可用实例。下图与[完整合成清单](superpowers/plans/2026-12-26-af-multi-app-and-handover.md#inventory)对应。

```text
shop.example.test → 外部负载均衡 → gw-a 或 gw-b ─┬─ /              → 各网关本地的 shop 静态包
                                                 ├─ /api/catalog/  → shop/catalog → catalog-01
                                                 ├─ /api/          → shop/api     → api-01 @ node-a
                                                 │                               → api-02 @ node-b
                                                 │                               → api-03 @ node-c
                                                 └─ /ws            → shop/ws      → ws-01
blog.example.test → gw-a                         ├─ /              → blog 静态包
                                                 ├─ /api/          → blog/api     → api-01 @ node-a
                                                 └─ /ws            → blog/ws      → ws-01
```

`catalog` 是演示独立 API 服务的合成例子，有独立上游池。商城的三个 `api` 实例提供相同接口，共用一个池。不同业务服务不能互为容灾副本。博客的 `api-01` 与商城同名，完整标识分别是 `demo/blog/api/api-01` 和 `demo/shop/api/api-01`。图中省略环境，终端始终显式指定。

| 对象 | 负责描述什么 | 允许的变化 |
|---|---|---|
| 环境 Environment | `demo` 为离线样本，`lab` 为隔离实验 | 相同应用 ID 在不同环境分别授权，未指定时拒绝 |
| 主机 Host | 运行位置、可信连接引用、运行方式和可达网络 | 一台可容纳多个应用和网关，跨机地址由清单指定 |
| 网关 Gateway | 一个可独立检查、加载和回退配置的 Nginx 部署 | 绑定主机，可服务多个站点。worker 数量不计入 N |
| 应用 Application | 业务、域名、数据和权限归属 | 目标是 `环境/应用`，移动副本无需改调查目标 |
| 服务 Service | 一个可独立部署的接口或进程角色 | `type` 说明职责，`protocol` 约定业务入口协议，每个服务独立定义实例和最低可用数 |
| 实例 Instance | 服务下有稳定 ID 的运行单元 | 指定主机，可配置零个或多个端点，单独观察版本、就绪与流量 |
| 端点 Endpoint | 一个实例上某种用途的监听端口 | `business` 接收业务流量，`metrics` 和 `admin` 分别用于指标与管理，均不参与业务分流 |
| 路由 Route | 网关集合、域名和匹配规则指向同一应用的服务或静态包 | 同一路由可在多个网关生效，同一网关可服务多个应用 |

**两层负载均衡各自验收。** 外部入口挑选网关，入口的地址、健康策略和故障切换由独立设施负责，首版只读取状态。每个网关按域名和路径选择服务，再在服务实例间[轮询分流](https://nginx.org/en/docs/http/load_balancing.html)。为每个网关单独验证 TLS、静态包、路由、实际实例和回退结果。多条 DNS 记录本身不证明故障已摘除。示例中的博客、单实例 WS、数据库和控制端仍可能是单点，不能据此承诺整站高可用。

**先做显式清单，暂不引入 Kubernetes、自动调度或自动扩缩容。** 需要第四个 API 时，由人指定主机和端口，生成带容量检查的变更提案。清单描述期望，观测分别记录每个实例和网关实际状态。计划绑定清单版本和实际状态摘要，发现偏差后重新核实。若 gw-b 未确认摘流，不能停掉它仍可能访问的实例。

```text
af inventory demo/shop                                   # 哪些网关和服务参与
af upstreams --service api demo/shop                     # 各网关期望与实际成员
af status --service api --instance api-02 demo/shop      # 只看这个实例
```

**怎么判断故障范围。** 如果只有经 gw-b 的请求返回 502，先对比两台网关访问同一服务的证据。若两台都只在 api-02 失败，先核对该实例的就绪、版本与请求。若 gw-b 断采，只能报告已看到的部分。人和 Agent 使用相同的目标解析和观测，任何写入都要另走审批。

## 三、从单机开始验证容器化

**第一步用一个共享的宿主机 Nginx 托管两个应用。** 各应用独立配置、身份、数据和版本。既有 systemd 路径继续支持。新增应用先在隔离环境用 Compose 运行 API 和 WS，React 发布静态包。增加网关时复制该网关负责的站点配置与资源，增加 API 实例只调整相关服务的上游池。无需为每套前端强制运行一个 Nginx 容器。

| 组件 | 仓库里已有的能力 | 建议与理由 |
|---|---|---|
| Go API 与迁移 | [api.Dockerfile](../devops/docker/api.Dockerfile) 已包含 `/app/api` 和 `/app/migrate` | 已能构建容器。既有主机保留 systemd，新增多实例时可以用单独的 Compose project 运行。迁移独立执行一次，需验证实际数据库状态 |
| Go WS | [ws.Dockerfile](../devops/docker/ws.Dockerfile) 独立服务 | 和 API 同一套应用、不同进程。按域名隔离 Origin 和票据。滚动或回切后验证重连，WS 无需数据库账号 |
| React + Vite | [前端配置](../frontend/web/src/shared/config/env.ts) 默认允许相对路径，[Release](../.github/workflows/release.yml) 打包 `web/dist` | 同域部署优先直接分发 `dist`，配相对 `/api/` 和同源 `/ws`。避免构建时写死某套实例的地址。[Vite 静态部署说明](https://vite.dev/guide/static-deploy.html) |
| 前端镜像 | [web.Dockerfile](../devops/docker/web.Dockerfile) 用内部 Nginx 在 8080 服务静态文件 | 保留给只交付镜像、要求前端独立发布或异构环境的场景。采用内部静态服务器时宿主机入口可继续统一处理 TLS。将来换 SSR 再增加应用运行时 |
| Nginx | [现有站点配置](../devops/nginx/agentforge.conf) 直接托管静态资源，反代 API、WS | 复用宿主机入口。每站独立 `server_name`、静态目录、证书引用、日志及唯一上游名。未知 Host 使用独立默认站点拒绝，避免误进第一个站点。[Nginx 请求匹配](https://nginx.org/en/docs/http/request_processing.html) |
| MySQL | [开发 Compose](../devops/docker/docker-compose.yml) 与[服务器数据组件](../devops/docker/server/docker-compose.yml) 有不同用途 | 实验先分应用独立测试库、账号和备份。是否共用数据库进程取决于隔离要求、资源和恢复目标。保留既有数据库部署，业务容器改造不自动触发搬库 |
| CLI 与执行器 | [独立 Go 模块](../backend/investigator/go.mod) 已存在 | CLI 优先单个 Go 可执行文件。将来主机执行器由 systemd 托管，独立于受管业务栈。禁止为管理容器而把 Docker socket 交给模型 |

**两个独立站点的例子**　这是 Step 12 的单机实验，端口与域名均为示意。每行的端口都只绑定宿主机回环，公网只经共享入口。初期一个站点一个域名，暂不增加子路径部署复杂度。

| 目标 | 域名 | 静态根目录 | API / WS 宿主端口 | Compose project |
|---|---|---|---|---|
| `lab/shop` | `shop.example.test` | `/srv/apps/shop/current/web/dist` | `15555 / 18090` | `af-shop` |
| `lab/blog` | `blog.example.test` | `/srv/apps/blog/current/web/dist` | `25555 / 28090` | `af-blog` |

```text
                  一套宿主机 Nginx · 80/443
                         │ 按域名匹配
            ┌────────────┴────────────┐
     shop.example.test           blog.example.test
     /      → shop 的 dist       /      → blog 的 dist
     /api/  → 127.0.0.1:15555    /api/  → 127.0.0.1:25555
     /ws    → 127.0.0.1:18090    /ws    → 127.0.0.1:28090
     独立网络、密钥、库和版本      独立网络、密钥、库和版本
```

容器内仍分别监听 55555 和 8090，同一宿主地址上的端口必须唯一。跨主机时，网关不能用自己的回环地址访问远端实例。到 Step 13 再改为通过受限私网访问，验证访问控制和实际可达性。两个前端都可请求相对路径，浏览器的域名决定走哪一套后端。保留 `/healthz` 的 API 转发和管理端点的公网拒绝规则。已有静态目录和后端地址稳定时，日常更换应用版本无需重载全机 Nginx。

**共享的代价**　一次错误的路由修改可能影响多个站点。每个站点单文件、单一配置所有者，改入口时持有主机级 Nginx 锁、检查整份配置、逐站回归。不同安全域、独立运维团队或不互信租户应先评估分主机或虚拟机隔离。增加一个前端 Nginx 容器本身不能解决共享宿主的风险。

## 四、学习路线与产品里程碑

沿用 Go 主线、Python 辅助和 C 模式。导师先讲“为什么”，演示能执行的最小版本。你关闭答案后在另一个案例上重写，先跑一条失败测试，再修到通过。我只评审当课改动并给一项故障练习，完成后再推进。每次约 60～90 分钟，按学习速度调整。

| 阶段 | 你要能独立完成的事 | 可验收成果 | 估计课次 |
|---|---|---|---|
| Step 9A · L0～L2 | 将 L0 已学的声明接到真实的本地 Go 函数 | `af status` 和 `af inventory` 读合成样本，`http_overview` 第一次返回证据，模型收到匹配 ID | 4～6 |
| Step 9B · L3～L4 | 手写有界循环，用 ADK Go 重做同一问题 | 对比终止条件、调用配对和违规请求。框架不得绕开授权 | 4～6 |
| Step 9C · L5～L10 | 控制上下文、证据质量、会话、审计和评测 | `af investigate`、`af replay`，离线 5 个业务案例、5 类故障和 3 个拓扑案例 | 10～14 |
| Step 10 | 不借助模型判断发布卡在哪，设计接管流程 | 模拟 `runs / inspect / halt / takeover`，演练未完成的变更 | 3～5 |
| Step 11 | 跨主机只读查询，区分连接失败与应用故障 | systemd 与 Compose 适配器、`doctor` 和人工手册，断开模型仍可查 | 3～5 |
| Step 12 | 在一台实验机并排运行两个独立站点 | 共享 Nginx、静态包、独立后端、跨站回归 | 5～8 |
| Step 13 | 把一个 API 服务扩到三个实例 | 单网关负载均衡、共享限流、数据库连接预算、摘流保护 | 5～8 |
| Step 14 | 用两个网关服务不同的应用集合 | 逐网关核对生效版本、回退和入口故障切换 | 4～7 |
| Step 15 | 编排经过人工审批的实例滚动发布 | 一次只换一个副本，迁移去重，部分失败时停下或按批准条件回切 | 6～9 |
| Step 16 | 在多个失败时点独立完成接管 | 断网、停模型、停 CLI、进程重启，留下实测时间与复盘 | 3～5 |
| Step 17 · 选修 | 由评测决定要加什么能力 | 按需验证只读 MCP、RAG、TUI 或多 Agent 对照 | 另估 |

按每周三次，Step 9 约 6～9 周。至 Step 16 共约 47～73 次课，不含环境准备、选修与生产验收。先完成 Step 9A，再根据实测进度修正。评测从 L10 起持续运行。Web 界面暂不进入主线。

## 五、首要验收是人能接管

把变更计划与任务记录留在独立协调端，在各主机保留本机操作日志，身份、批准范围、任务 ID、开始前版本、当前阶段、证据和最后一次现场核验都可独立取回。Agent 掉线只是客户端离开，不能据此认定发布失败，更不能再次提交同一变更。

| 故障 | 人能做的第一件事 | 禁止的捷径 |
|---|---|---|
| 模型或聊天工具不可用 | 人类身份直接运行 `af status`、`af runs`、`af inspect` | 要求先恢复模型或读取聊天历史 |
| 脱离客户端的任务仍在运行 | 检查任务所有者与现场状态，需要时请求安全暂停 | 直接删锁、杀迁移、并发重发 |
| Agent 行为异常 | 由人通过独立身份阻止新写入与下一次自动变更，核实在途动作后接管 | 让 Agent 自行解锁或自行批准 |
| 远端执行器损坏 | 独立人工登录，核实进程和锁，按离线手册操作。SSH 也不可用时走预先验证的控制台 | 把唯一凭据放在同一个 Agent 工作区 |

每次演练都要记录阻止自动写入、确认实际流量、完成接管和恢复健康的时间，以及未解决的不确定项。详细场景和建议门槛见[接管验收](superpowers/plans/2026-12-26-af-multi-app-and-handover.md)。

## 六、实施边界

- 离线 CLI 保留当前 [ADR-0001](adr/0001-repository-and-platform-baseline.md) 的 systemd + Nginx 基线和 [ADR-0002](adr/0002-http-ws-split-and-ticket-auth.md) 的双服务契约。现有 API、WS、前端和生成模板继续可用。
- 默认离线，先在本地完成课程，再使用专门创建的隔离实验机。任何真实模型调用、真实主机连接、发布权限和生产切换各自单独决定。学习计划不能授予生产权限。
- 首版完成的判据是关闭 AI 仍能完成日常观察和故障接管，新旧版本与配置能核对，更新一个站点不会把请求导向另一个站点。任何一步失败都允许停留在上一个已验收阶段。
