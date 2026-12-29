# AgentForge

[![AgentForge CI](https://github.com/kael777/agentforge/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/kael777/agentforge/actions/workflows/ci.yml)
[![Secret Scan](https://github.com/kael777/agentforge/actions/workflows/secret-scan.yml/badge.svg?branch=main)](https://github.com/kael777/agentforge/actions/workflows/secret-scan.yml)

AgentForge 的目标是做一款 **AI 原生的 CLI 运维工具**。日常可以让 Agent 查询故障、准备发布，值班人随时可以在终端核对进度、暂停自动化并接管。人和 Agent 复用同一套命令，权限分别授予。

当前处于 Step 9。[首版离线 af CLI](./backend/investigator/README.md) 支持查看清单、查询状态、逐实例检查、摘流预演、审计查询和历史回放。仅使用内嵌的商城与博客样本，多应用发布和人工接管仍在设计中。现有 API、WS 和 React 前端保留为应用模板和首批实验对象。

[产品路线与多网关拓扑](./docs/agentforge-cli.md) · [Step 9 实施计划](./docs/superpowers/plans/2026-12-26-af-cli-and-agent.md) · [Agent 学习计划](./docs/superpowers/plans/2026-12-25-step-09-agent-engineering-learning.md) · [Step 10～17 部署与接管计划](./docs/superpowers/plans/2026-12-26-af-multi-app-and-handover.md)

## 目录

```text
agentforge/
├── .github/workflows/       CI 与完整 Release
├── backend/
│   ├── api/                 Go + Fiber + GORM + MySQL 后端
│   ├── investigator/        离线 af CLI 与排障 Agent 的独立 Go 模块
│   └── ws/                  Go + net/http WebSocket 实时服务
├── frontend/
│   └── web/                 通用 React + Vite 前端
├── templates/               三个模板的说明与生成入口
├── devops/
│   ├── docker/              Dockerfile 与 Docker Compose
│   ├── env/                 生产环境变量示例
│   ├── nginx/               Nginx 配置
│   ├── scripts/             Windows、Linux 和 macOS 脚本
│   └── systemd/             systemd unit
├── docs/adr/                架构决策记录
├── dist/                    本地构建产物，不提交 Git
└── Makefile                 Linux、macOS 和 CI 的统一入口
```

## 实施进度

每个阶段分别记录实现、验收环境和仍待验证的部分。

| Step | 一句话 | 关键词 |
|---|---|---|
| [1](./docs/logs/step-01-network.md) | 三台机器用 WireGuard 组成一个私有网段，只有 hub 有公网入口 | 组网 |
| [2](./docs/logs/step-02-security-baseline.md) | 认证、CSP、限流、依赖漏洞扫描，把代码层面的口子先堵住 | 安全基线 |
| [3](./docs/logs/step-03-deploy.md) | 从手工上线到固定制品发布，能用一条命令发布与回滚 | 发布 |
| [4](./docs/logs/step-04-observability.md) | 日志与指标集中到 hub，能回答"当时发生了什么" | 日志 |
| [5](./docs/logs/step-05-alerting.md) | 三条探针覆盖主机、入口、业务，告警只从一个出口发出 | 监控告警 |
| [6](./docs/logs/step-06-backup.md) | 每天自动备份到对象存储，价值由最近一次恢复成功决定 | 备份 |
| [7](./docs/logs/step-07-incident.md) | 只读取证已完成：一条命令拉齐日志、指标、备份并出报告；自动触发与模型分析未启用 | 排障取证 |
| [8](./docs/logs/step-08-reliability.md) | 发布回滚、备份时效、取证修正和 MySQL 恢复演练已在本地验证，生产待验收 | 可靠性 |
| [9](./backend/investigator/README.md) | 离线 CLI 支持指标查询、摘流预演与回放，L3 根据观测继续查询或结束调查 | CLI 与 Agent 开发 |

Step 1～8 的实施记录在 [`docs/logs/`](./docs/logs/)，验收结果在
[`verification.md`](./docs/logs/verification.md)。

### 先用终端查看商城状态

在仓库根目录运行以下命令。需要 Go 1.27.5，首次测试会下载 Go 依赖，无需模型密钥和 Docker。

```powershell
cd backend/investigator
go test ./...
go run ./cmd/af status demo/shop
go run ./cmd/af check --service api demo/shop
go run ./cmd/af drain --dry-run --service api --instance api-01 demo/shop
```

完整的 [CLI 实验与 L0 指南](./backend/investigator/README.md) 包含 JSON 输出、审计回放与单轮模型练习。运行 `go run ./cmd/l0` 观察假模型请求，再运行 `go run ./cmd/l1 --tools` 查看 SDK 发往本机的实际 JSON。参见 [L1 教程与独立练习](./backend/investigator/cmd/l1/README.md)。

用 `go run ./cmd/l2 demo/shop` 体验 [L2 工具往返](./backend/investigator/cmd/l2/README.md)，再用 `go run ./cmd/af metrics --window 15m demo/shop` 核对计数。

对比 `go run ./cmd/l3 --window 5m demo/shop` 与 `go run ./cmd/l3 --window 15m demo/shop`，观察 [L3 有界循环](./backend/investigator/cmd/l3/README.md) 如何根据工具返回的 5xx 数量选择下一步。

运行 `go run ./cmd/l4 demo/shop`，跟着 [L4 Google ADK Go 教程](./backend/investigator/cmd/l4/README.md) 对比手写循环和事件流，完成四个配置填空。

## 技术选型

**应用层**

| 软件 | 用途 | 为什么用它 |
|---|---|---|
| Go 1.27 | 后端语言 | 单二进制部署、并发模型适合长连接、静态类型便于长期维护 |
| Fiber v3 | HTTP 框架 | 基于 fasthttp，中间件生态完整；相比 Gin 的超时与关停控制更明确 |
| GORM | ORM | 简单 CRUD 少写样板；复杂查询仍可退回原生 SQL |
| MySQL 8.4 | 数据库 | 通用、运维熟悉；本项目的隔离模型靠应用层保证，不需要 PostgreSQL 的高级特性 |
| golang-jwt + bcrypt | 认证 | 标准实现，不自己发明密码学 |
| coder/websocket | WebSocket | 基于 `net/http`，context 语义完整，关闭码清晰；比在 fasthttp 上 hijack 更可控 |
| client_golang | 指标 | 标准 exposition 格式，直方图与采集器不用自己维护 |
| log/slog | 日志 | 标准库，结构化输出，便于统一脱敏 |

**前端**

| 软件 | 用途 | 为什么用它 |
|---|---|---|
| React 19 + TypeScript | UI | 类型贯穿到接口边界，改接口时编译期就能发现 |
| Vite | 构建 | 开发热更新快，生产构建产物简单（纯静态） |
| TanStack Query | 服务端状态 | 缓存、重试、失效策略内置，不用自己写 loading/error 状态机 |
| Zod | 运行时校验 | 接口返回值与环境变量在运行时也校验，不只靠类型 |
| Vitest + oxlint | 测试与检查 | 与 Vite 同源配置，启动快 |

**工程与质量**

| 软件 | 用途 | 为什么用它 |
|---|---|---|
| GitHub Actions | CI | 与仓库同处一个平台，Tag 直接触发 Release |
| Gitleaks | 密钥扫描 | 扫历史而不只是工作区；用精确放行而非整类文件放行 |
| govulncheck | 依赖漏洞 | 只报**可达**调用路径，噪音远小于普通 SCA 扫描 |
| npm audit | 前端依赖 | 只对运行时依赖设门禁，避免构建工具告警阻塞无关 PR |
| wg-config.py | 隧道配置生成 | 节点超过 5 台后手改配置必然漏 peer；清单驱动 + 地址冲突检查 |

**运维基建**（Step 3～7 引入）。完整的版本与部署位置见 [软件清单](docs/inventory.md)。

| 软件 | 用途 | 为什么用它 |
|---|---|---|
| WireGuard | 跨机组网 | 完全开源、无外部依赖；三台机器两组公钥即可，出问题能逐层排查 |
| Nginx | 入口 | TLS 终止、静态资源、反代；比在应用里处理 TLS 更成熟 |
| systemd | 进程管理 | 崩溃重启、资源限制、`ProtectSystem` 等加固项开箱可用 |
| Pipewright | 发布 | 固定制品 + 审批 + 回滚；替代手工 SSH 部署 |
| Loki + Alloy | 日志 | 索引标签而非全文，存储成本低；Alloy 一个进程同时收日志和指标 |
| Prometheus | 指标 | 拉/推模型成熟，与应用的 `/metrics` 直接对接 |
| Grafana | 看板 | 数据源与 dashboard JSON 可版本化，不靠手点 |
| Uptime Kuma | 探活与告警 | 三条监控（主机存活/登录/健康页）+ Telegram 通知；界面只做展示 |
| Restic | 备份 | 去重、加密、可校验；`--stdin-from-command` 能发现上游失败 |
| Cloudflare（计划中） | 入口防护 | 隐藏源站、抗 DDoS、真实 IP 回源；尚未接入，见「几个关键取舍」 |

### 几个关键取舍

- **WireGuard 而不是 Tailscale**：不依赖第三方控制面，三台机器的密钥与路由完全自己掌握；代价是加机器要手改配置。
- **HTTP 与 WebSocket 拆成两个进程**：超时与关停语义不同，混在一起会互相拖累。理由与备选方案见 [ADR-0002](docs/adr/0002-http-ws-split-and-ticket-auth.md)。
- **自己写 JWT 中间件**：`gofiber/contrib/jwt` 的 `Claims` 是跨请求共享的同一个对象，存在并发隐患；自己写能显式校验算法、`iss`、`aud`、`exp`。
- **先单实例，不先做高可用**：Loki、Prometheus、Kuma 都是单点。先把链路跑通、把备份和恢复演练做完，再谈集群。
- **WAF 与抗 DDoS 交给 Cloudflare（待接入）**：应用层不做 WAF、不维护 IP 信誉库。当前域名直连源站，这一层尚未生效——**接入前，抗 DDoS 能力为零**，属于明确的待办而不是已完成项。



## 作为模板使用

`backend/api`、`backend/ws`、`frontend/web` 同时就是这个仓库的三个模板，
没有第二份副本。生成一个独立项目：

```bash
python devops/scripts/new-project.py --template api --name my-service \
  --target ../my-service --module github.com/acme/my-service --init-git
```

生成结果自包含：改好 module path 与所有 import、带上自己的 Dockerfile、
生成随机密钥的 `.env`。模板包含什么、如何验证见 [templates/README.md](templates/README.md)。

## 环境要求

- Go 1.27.5+（`go.mod` 声明的最低工具链版本，低于它会自动下载对应工具链）
- Node.js 24+
- Docker 与 Docker Compose
- Windows 使用 PowerShell；Linux/macOS/CI 可使用 Make 和 Bash

## 第一次准备

Windows：

```powershell
cd path\to\agentforge
Copy-Item backend\api\.env.example backend\api\.env
Copy-Item backend\ws\.env.example backend\ws\.env
Copy-Item frontend\web\.env.example frontend\web\.env
Push-Location frontend\web
npm ci
Pop-Location
```

Linux/macOS：

```bash
make bootstrap
```

## 开发

Windows：

```powershell
.\devops\scripts\dev.ps1
```

Linux/macOS：

```bash
make dev
```

开发环境会启动 MySQL、执行 migration，然后启动：

- Go API：`http://localhost:55555`
- React Web：`http://localhost:5173`

实时服务在另一个终端单独启动。开发脚本只在缺少文件时复制 WS 示例配置。自定义密钥时，两个服务的 `WS_TICKET_SECRET` 必须一致，并与 `JWT_SECRET` 不同。

```powershell
cd backend\ws
go run ./cmd/ws
```

端到端自检（API 与实时服务都在运行时）：

```powershell
.\devops\scripts\ws-smoke.ps1
```

图形界面调试：启动前端后打开 <http://localhost:5173/realtime-console.html>。
页面会自己完成登录取票、连接、订阅、发布和心跳。

停止应用进程后，使用以下命令停止 MySQL：

```powershell
docker compose -p agentforge -f devops\docker\docker-compose.yml down
```

## 测试与构建

Windows：

```powershell
.\devops\scripts\test.ps1
.\devops\scripts\build.ps1
.\devops\scripts\check.ps1
```

Linux/macOS/CI：

```bash
make test
make build
make check
```

运维回归和本地恢复演练单独运行。需要 Python 3.10+、Docker Linux 容器，演练还需要 Go。首次会拉取缺少的镜像。Linux/macOS 可用 `make test-ops` 和 `make restore-drill`。

```bash
python devops/tests/run.py
python devops/scripts/restore-drill.py
```

演练使用临时 MySQL、随机凭据和本地 Restic 仓库，结束后清理容器。不读取线上配置，无需开放数据库端口。详见 [Step 8 实施与验收](docs/logs/step-08-reliability.md)。

`build` 会生成多个平台的 Go 二进制，并构建 React `dist`。

需要能直接部署的归档（二进制 + systemd/Nginx/env 示例）时加 `pack`：

```powershell
.\devops\scripts\build.bat linux amd64 pack
```

版本号自动取自 `git describe`，不要手写。命令表、`pack` 包含什么、
以及"版本号从哪来"见 [devops/README.md](devops/README.md#构建与打包)。

## 发布

正式 Release 由 GitHub Actions 构建，本地命令只负责校验、创建并推送版本 Tag：

```bash
make publish VERSION=v0.1.0
```

Windows 不安装 Make 时：

```powershell
.\devops\scripts\publish.ps1 -Version v0.1.0
```

CI 会将 Go 二进制、React `dist` 和部署配置组成同一个不可变制品，生成 SHA256 后创建 GitHub Release。发布不等于生产部署，生产部署仍需单独审批。

## 当前进度

| 模块 | 状态 | 说明 |
| --- | --- | --- |
| Go API 基线 | ✅ | Fiber + GORM + MySQL，分层、DI、优雅退出 |
| 安全基线 | ✅ | 公网/管理端口拆分、响应头与日志脱敏、限流、token 作用域校验、生产配置校验 |
| 可观测性（应用侧） | ✅ | `/metrics`：请求、延迟、并发、连接池、Go 运行时 |
| 可观测性（采集侧） | ✅ | A → Alloy → Loki / Prometheus → Grafana 已验收。Trace 尚未接入 |
| WebSocket 实时服务 | ✅ | 一次性票据、Origin 白名单、连接与速率限制、优雅关闭 |
| React/Vite 前端 | ✅ | 路由、请求、Zod 校验、测试与构建 |
| 部署配置 | ✅ | systemd、Nginx、Docker、跨平台构建。Pipewright 在测试机演练，Step 8 回滚改动仅本地验证 |
| CI / Release | ✅ | CI 检查三个 Go 模块，Tag 触发不可变制品构建，学习模块不进入发布包 |
| 备份与恢复演练 | 🟡 | B 已有 dump 验收。本地 MySQL 5.7 和 8.4 合成数据恢复通过，真实快照恢复和时效告警上线待验收 |
| 只读排障取证 | ✅ | 可手动取证。Step 8 增加按服务检查备份，需配置备份清单 |
| AI 排障 Agent | 🟡 | [L1 单轮调用](./backend/investigator/cmd/l1/README.md) 可显式选择 DeepSeek 云端。[L2](./backend/investigator/cmd/l2/README.md) 演示工具往返，[L3 手写循环](./backend/investigator/cmd/l3/README.md) 和 [L4 ADK Go](./backend/investigator/cmd/l4/README.md) 用离线模型对照执行，尚未接入生产或自动触发 |

已知限制：

- WebSocket 票据的单次使用依赖进程内缓存，多实例部署需要改用共享存储。
- 关闭握手最长约 5 秒（`coder/websocket` 行为），因此排空预算不得小于该值。
- `.github/workflows/ci.yml` 使用 `go test -race`，但 Windows 开发机缺少 gcc，未能本地验证。

说明文档：后端接口见 `backend/api/README.md`，实时服务协议见 `backend/ws/README.md`，前端见 `frontend/web/README.md`，部署见 `devops/README.md`；安全边界与「每条控制对应哪个测试」见 [docs/security/THREAT-MODEL.md](docs/security/THREAT-MODEL.md)。
