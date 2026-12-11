# 软件清单

> 用途：回答「这台机器上跑着什么、什么版本、配置在哪、怎么升级」。
> 选型理由见 [README 的技术选型](../README.md#技术选型)，那份讲"为什么"，这份讲"是什么"。
>
> 版本以本文为准；升级后同步更新。标 ⚠️ 的表示有需要注意的地方。

## 1. 生产运行时（A）

| 组件 | 版本 | 许可 | 部署方式 | 配置 / 数据 |
|---|---|---|---|---|
| MySQL | 8.0.x（宝塔安装） | GPLv2 | 系统包 | `/etc/my.cnf`、`/www/server/data` |
| Nginx | 宝塔自带版本 | BSD-2 | 系统包 | `/www/server/panel/vhost/nginx/` |
| WireGuard | 内核模块 + `wireguard-tools` | GPLv2 | 系统包 | `/etc/wireguard/wg0.conf` |
| agentforge-api | 发布制品 | 私有 | systemd | `/etc/agentforge/api.env` |
| agentforge-ws | 发布制品 | 私有 | systemd | `/etc/agentforge/ws.env` |
| Alloy | latest（⚠️ 未固定版本） | Apache-2.0 | 静态二进制 | `/etc/alloy/config.alloy`、`/etc/alloy/targets/` |
| fail2ban（建议装） | — | GPLv2 | 系统包 | `/etc/fail2ban/jail.d/sshd.local` |

## 2. 运维基建（hub）

| 组件 | 版本 | 许可 | 部署方式 | 配置 / 数据 |
|---|---|---|---|---|
| Loki | **3.3.2** | AGPL-3.0 | Docker | `infra/loki-config.yml`、volume `loki-data` |
| Prometheus | **3.1.0** | Apache-2.0 | Docker | `infra/prometheus.yml`、volume `prom-data` |
| Grafana | **11.4.0** | AGPL-3.0 | Docker | provisioning 目录、volume `grafana-data` |
| nginx（认证反代） | **1.27-alpine** | BSD-2 | Docker | `infra/nginx.conf`、`htpasswd` |
| Uptime Kuma | **1.23.16** | MIT | Docker | volume `kuma-data` |
| Pipewright | **2.5.0** | 见上游 | 静态二进制 + systemd | `/opt/pipewright`、SQLite、`master.key` |
| Restic | **0.20.0**（官方二进制） | **BSD-2** | `/usr/local/bin` | `/etc/restic/env`、`/etc/restic/password`、`/etc/restic/mysql.cnf` |
| Docker Engine | 系统版本 | Apache-2.0 | 系统包 | `/etc/docker` |

## 3. 构建与 CI

| 组件 | 版本 | 用途 |
|---|---|---|
| Go | **1.27.5** | 后端编译；版本由 `go.mod` 决定，CI 用 `go-version-file` 读取 |
| Node.js | 24 | 前端构建 |
| Vite | 见 `package.json` | 前端打包 |
| GitHub Actions | — | CI：测试、漏洞扫描、镜像构建、模板生成检查 |
| Gitleaks | — | 密钥扫描（含历史） |
| govulncheck | — | Go 可达漏洞扫描 |

## 4. 外部服务

| 服务 | 用途 | 凭据存放 |
|---|---|---|
| Telegram Bot API | 告警通知 | `/etc/agentforge/notify.conf` |
| HiChina / GoDaddy | 域名与 DNS | 密码管理器（H7） |
| GitHub | 代码与 CI | 密码管理器（H8） |

> **Cloudflare（源站防护）尚未接入**，计划在 Step 5 之后实施：届时源站只接受 CF 网段，隐藏真实 IP，并提供抗 DDoS。
> 当前域名直连源站，TLS 由 Let's Encrypt 提供。

## 5. 需要注意的几条

### ⚠️ Alloy 未固定版本

`curl .../releases/latest/download/...` 每次装到的可能是新版本。Alloy 的配置语法仍在演进，版本漂移会导致"同一份配置在另一台机器上起不来"。

建议：装完后把版本记在这里，新增机器时用同一个版本：

```bash
alloy --version
```

### ⚠️ MySQL 版本表述不一致

README 写的是 8.4，A 上实际是宝塔安装的 8.0，B 上是 **MySQL 5.7**（长期运行、有真实数据）。

三条影响：
- 恢复演练的镜像版本必须与源一致（8.0 的 dump 不能反向导入 5.7）
- B 上的 `mysqldump` 是 MariaDB 10.11 客户端，不认 `--set-gtid-purged` 这类 MySQL 专有选项
- **5.7 已于 2023-10 结束支持**，不再有安全更新，升级路径需单独规划

### ⚠️ 两个 AGPL 组件

Loki 与 Grafana 是 AGPL-3.0。**自用不构成分发，没有额外义务**；如果将来把这个仓库作为商业产品交付，需要重新评估（AGPL 对"通过网络提供服务"有特殊条款）。

### 单点组件

Loki、Prometheus、Grafana、Kuma、Pipewright 都是单实例、无副本。这是有意的取舍（见 README「先单实例，不先做高可用」），前提是**备份与恢复演练到位**。

## 6. 升级约定

| 类型 | 做法 |
|---|---|
| 应用（api/ws/前端） | 走 `agentforge-release`，可回滚到上一版 |
| Docker 组件 | 改 compose 里的 tag → `docker compose up -d`；**先备份数据卷** |
| 静态二进制（Alloy/Pipewright/Restic） | 下载新版本 → 校验 sha256 → 替换 → 重启 |
| 系统包（MySQL/Nginx/WG） | 随系统更新；大版本升级前先做一次恢复演练 |

**通用要求**：升级前跑一次备份，升级后确认监控（Kuma 三个监控 + Grafana 面板）正常。
