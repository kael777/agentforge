# 服务清单：哪台机器跑什么

> 用途：出问题时先看"它应该在哪台机器上"，再登上去核对。
> 与 `docs/inventory.md` 的分工：那份讲**软件与版本**，这份讲**部署位置与职责**。

## 0. 全景

```
hub（基建，有公网入口）
  ├── Docker：Loki / Prometheus / Grafana / authproxy / Uptime Kuma
  ├── systemd：Pipewright、restic 备份 timer
  └── 职责：日志与指标集中、看板、告警、发布平台、备份调度

A（应用机，跑业务）
  ├── systemd：agentforge-api、agentforge-ws、Alloy
  ├── 宝塔：Nginx、MySQL 8.0
  └── 职责：对外提供服务

B（应用机 / 实验库）
  ├── 宝塔或系统包：MySQL 5.7（**唯一有真实业务数据的库**）
  └── systemd：restic 备份 timer
```

## 1. Hub

### 1.1 Docker 服务（`devops/docker/infra/`）

| 容器 | 端口 | 作用 | 配置 |
|---|---|---|---|
| `agentforge-obs-loki-1` | 3100（仅 compose 内网） | 日志存储，7 天保留 | `loki-config.yml` |
| `agentforge-obs-prometheus-1` | 9090（仅 compose 内网） | 指标存储，15 天 / 4 GB | `prometheus.yml` |
| `agentforge-obs-grafana-1` | `127.0.0.1:3000` | 看板，走 SSH 隧道访问 | `grafana/provisioning/` |
| `agentforge-obs-authproxy-1` | `10.88.0.1:3100`、`10.88.0.1:9091` | 给写入与只读查询加 basic auth | `nginx.conf` |
| `agentforge-uptime-uptime-kuma-1` | `127.0.0.1:3001` | 三条探针（主机存活 / 登录 / healthz） | 界面配置 |

**为什么必须经过 authproxy**：Loki 与 Prometheus 都没有内建认证，而 wg 网内不等于可信。

| 路径 | 账号 | 权限 |
|---|---|---|
| `/loki/api/v1/push`、`/api/v1/write` | `agentforge` | 只能写 |
| `/loki/api/v1/query*`、`/api/v1/query*` | `readonly` | 只能读 |

### 1.2 systemd（hub）

| unit | 作用 | 状态 |
|---|---|---|
| `pipewright.service` | 发布平台（Step 3.6） | 运行 |
| `agentforge-backup-config.timer` → `agentforge-backup@config` | 备份 hub 上的配置文件 | 建议启用 |
| `agentforge-backup-volumes.timer` → `@volumes` | 备份 Grafana / Kuma 的 SQLite 卷 | 建议启用 |
| `agentforge-backup-verify.timer` → `@verify` | 每周校验仓库完整性 | 建议启用 |
| `agentforge-backup-prune.timer` → `@prune` | 每周按 tag 删旧快照 | 建议启用 |
| `agentforge-backup-freshness.timer` → `@freshness` | 按主机、类型、路径检查快照时效 | Step 8 新增，需清单和显式启用，尚未部署 |
| `agentforge-gateway.socket` + `agentforge-gateway@.service` | 实验性 socket 方案，HTTP 请求体解析未通过 | 已放弃，勿启用 |
| `agentforge-gateway.service` | Python 常驻实现，bootstrap 的可选安装项 | 未启用，当前仍手工取证 |

> `prune` 会锁仓库，**只应在一台机器上启用**（约定是 hub）。

## 2. A（生产应用机）

| unit / 组件 | 作用 | 端口 | 单元文件 |
|---|---|---|---|
| `agentforge-api.service` | HTTP 后端 | 公网 `55555`（回环）+ 管理 `55556` | `devops/systemd/` |
| `agentforge-ws.service` | WebSocket 服务 | 公网 `18090`（回环）+ 管理 `18091` | 同上 |
| `alloy.service` | 采集日志与指标推给 hub | 管理 `127.0.0.1:12345` | 同上 |
| `agentforge-backup-config.timer` | 备份 `/etc/agentforge` 等配置，Step 6 记录为待启用 | —— | 同上 |
| `agentforge-backup-mysql.timer`（如该机有库） | 备份 MySQL | —— | 同上 |
| `agentforge-probe.timer` | 交叉探针 | —— | **已停用**，Kuma 取代 |
| Nginx（宝塔） | 入口、TLS、反代 | `80` / `443` | 宝塔管理 |
| MySQL 8.0（宝塔） | 业务库 | `3306`（回环） | 宝塔管理 |

**端口约定**：业务端口只绑 `127.0.0.1`，由 Nginx 反代；管理端口（`readyz`/`version`/`metrics`）只对本机开放。所以采集器必须在同一台机器上跑。

## 3. B（应用机 / 实验库）

| 组件 | 作用 | 状态 |
|---|---|---|
| MySQL 5.7 | **唯一有真实业务数据的库**（`clinic`、`mistake_book`） | 运行 |
| `agentforge-backup@.service` + `agentforge-backup-mysql.timer` | 每天 03:20 dump 两个库进 restic | 运行 |
| Alloy | 未装 | 未部署 |

> B 的 MySQL 5.7 已于 2023-10 结束支持；恢复演练的镜像版本必须是 5.7。

## 4. 定时任务计划

以下为计划时间，启用状态见各机器清单。Step 8 只做本地演练，详情见[验收记录](./logs/step-08-reliability.md)。

| 频率 | 机器 | 任务 | 作用 |
|---|---|---|---|
| 03:10 | A、hub | `agentforge-backup@config` | 配置文件 |
| 03:20 | B（后续 A） | `agentforge-backup@mysql` | 数据库 dump |
| 周日 03:30 | hub | `agentforge-backup@volumes` | 监控数据卷 |
| 周日 05:00 | hub | `agentforge-backup@verify` | 仓库校验 |
| 周日 05:30 | hub | `agentforge-backup@prune` | 删旧快照 |
| 每小时第 45 分钟，随机延迟最多 2 分钟 | hub | `agentforge-backup@freshness` | 可选的漏跑告警，未上线 |
| 每 60s | hub | Uptime Kuma 检查 | 三条探针 |

## 5. 一键核对本机在跑什么

在任何一台机器上执行：

```bash
# systemd 服务
systemctl list-units --type=service --state=running | grep -E 'agentforge|alloy|pipewright|mysql|nginx'

# 定时任务
systemctl list-timers --all | grep -E 'agentforge'

# 容器
docker ps --format 'table {{.Names}}\t{{.Image}}\t{{.Status}}\t{{.Ports}}'

# 端口
ss -tlnp | grep -E ':(3000|3001|3100|55555|55556|18090|18091|9091)\b'
```

**期望与实际不符时**，先看第 4 节的定时任务表确认"这台该有什么"。

## 6. 未部署 / 已停用的东西

| 项 | 状态 | 原因 |
|---|---|---|
| `agentforge-probe.timer` | 停用 | Kuma 三条监控覆盖了它的职责；脚本保留作手工排查 |
| `agentforge-gateway.*` | 未部署 | 自动触发取证还没落地（见 Step 7 遗留） |
| Alloy（B） | 未部署 | B 只有数据库，没有需要采集的日志 |
| Cloudflare | 未接入 | 源站目前直连，抗 DDoS 为空缺 |

## 6.5 两个已知的结构性摩擦

这两条不是 bug，是架构决定的；换方案之前每次都会遇到。

### 容器访问宿主服务要过防火墙

Kuma 在 Docker 网桥里（`172.x`），gateway 监听在宿主的 wg 地址（`10.88.0.1`）。
容器到宿主的包要过 ufw 的 INPUT 链，而默认是 `deny (incoming)`：

```bash
sudo ufw allow from 172.16.0.0/12 to any port 8088 proto tcp comment 'docker to gateway'
sudo ufw reload
```

**长期解法**：把这类"接收容器请求"的小服务容器化，与调用方放同一 compose 网络，
用服务名直连——就不用每次配防火墙。

### 凭据文件脚本不生成

`restic/env`、`restic/password`、`notify.conf`、`obs-readonly`、`mysql.cnf`
都需要从密码管理器取值。bootstrap 只检测存在性并把模板打印出来。

## 7. 加一台新机器时

```bash
# 应用机
sudo bash devops/scripts/agentforge-bootstrap.sh --role app --with-mysql --with-alloy --instance app-a

# 基建机（含监控栈外围的备份 timer）
sudo bash devops/scripts/agentforge-bootstrap.sh --role hub

# 可选，先按 Step 8 配置备份清单和通知。这里仅预览，不启用 webhook
bash devops/scripts/agentforge-bootstrap.sh --role hub --with-incident --with-freshness --dry-run
```

装完回来更新本文第 2、3 节与 `docs/inventory.md`——**文档不跟着改，下次就得靠猜**。
