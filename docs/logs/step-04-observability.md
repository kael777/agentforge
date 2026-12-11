# Step 4：日志与指标

> 日期：2026-12-11 ｜ 环境：基建机（新 hub）+ 生产 A ｜ 状态：完成（A 已接入，B 未部署）

## 0. 这一步做什么

一句话：**服务出问题时，能回答"哪个版本、哪台机器、什么时候、发生了什么"**。

```
A 上的服务 ──journald──┐
                        ├──► Alloy ──wg──► authproxy ──► Loki / Prometheus
A 上的 /metrics ────────┘                        │
                                                 ▼
                                    开发机 ──SSH 隧道──► Grafana
```

四个小步：

| 小步 | 内容 | 产物 |
|---|---|---|
| 4.1 | 观测后端 | Loki + Prometheus + Grafana + 认证反代 |
| 4.2 | 写入认证 | basic auth，匿名写入被拒 |
| 4.3 | 应用机采集 | Alloy 推日志与指标 |
| 4.4 | 看板与验收 | 六个面板 + 制造错误可查 |

## 1. 观测后端

### 1.1 端口纪律

沿用 Step 1 的规则：**只有 nginx 在 wg 地址上监听**，其余都在 compose 网络内。

| 组件 | 监听 | 谁能访问 |
|---|---|---|
| Loki | 仅 compose 网络 | 内部 |
| Prometheus | 仅 compose 网络 | 内部 |
| authproxy | `10.88.0.1:3100`、`10.88.0.1:9091` | wg 网内 + basic auth |
| Grafana | `127.0.0.1:3000` | SSH 隧道 |

```bash
sudo ufw allow from 10.88.0.0/24 to any port 3100 proto tcp
sudo ufw allow from 10.88.0.0/24 to any port 9091 proto tcp
```

### 1.2 保留期

| 组件 | 保留 | 配在哪 |
|---|---|---|
| Loki | 7 天 | `loki-config.yml` 的 `limits_config.retention_period` + `compactor.retention_enabled` |
| Prometheus | 15 天 / 4 GB | **启动参数** `--storage.tsdb.retention.*` |

两处细节：

- Loki 少了 `compactor.retention_enabled: true`，超期数据只是"查不到"，**磁盘照样增长**
- Prometheus 的保留期不能写进配置文件，只能作为启动参数

### 1.3 启动

```bash
cd devops/docker/infra
cp .env.example .env            # 填 GRAFANA_ADMIN_PASSWORD
docker run --rm httpd:2.4-alpine htpasswd -nbB agentforge '<强密码>' > htpasswd
sudo chown root:101 htpasswd    # 容器内 nginx worker 是 uid 101
sudo chmod 640 htpasswd
docker compose up -d --wait
```

## 2. 写入认证

Loki 与 Prometheus **本身都没有认证**，所以前面挂了一个 nginx 反代：只放行两个写入路径，其余一律 404。

```nginx
location /loki/api/v1/push { auth_basic ...; proxy_pass http://loki; }
location /api/v1/write     { auth_basic ...; proxy_pass http://prom; }
location /                   { return 404; }
```

### 2.1 认证要测三条，不是一条

| 请求 | 期望 | 证明了什么 |
|---|---|---|
| 不带凭据 | 401 | 拒绝匿名 |
| 带**错误**凭据 | 401 | 真的在比对密码 |
| 带**正确**凭据 | 非 401/500（400 也算） | 文件可读、密码正确、转发通 |

**只测第一条会得到一个永远为真的结论**：nginx 对无凭据请求直接发 challenge，根本不读密码文件。
即使 `htpasswd` 不存在或不可读，也照样返回 401。

## 3. 应用机采集（Alloy）

### 3.1 两个来源

| 数据 | 来源 | 原因 |
|---|---|---|
| 日志 | **journald** | 服务由 systemd 托管，slog 输出到 stdout，没有落盘文件 |
| 指标 | `127.0.0.1:55556` / `127.0.0.1:18091` | Step 2 把 `/metrics` 从公网挪到管理端口 |

所以**不需要为采集开放任何新端口**——这是当初拆管理端口的直接收益。

### 3.2 两个前置条件

```bash
sudo usermod -aG systemd-journal alloy    # 否则读不到 journal，且不报错
```

以及**每个 unit 一个 journal source**（原因见坑 5.4）。

### 3.3 凭据

```bash
printf '%s' '<htpasswd 的密码>' | sudo tee /etc/agentforge/obs.password >/dev/null
sudo chown root:alloy /etc/agentforge/obs.password
sudo chmod 640 /etc/agentforge/obs.password
```

必须用 `printf`：`tee`/`heredoc` 会多一个结尾换行，Alloy 把它当密码发出去就是 401。

## 4. 看板与验收

### 4.1 看板

provision 的 `agentforge-overview` 六个面板：

| 面板 | 数据源 | 看什么 |
|---|---|---|
| 请求速率（按路由） | Prometheus | 流量分布 |
| 5xx 比例 | Prometheus | 1% 黄、5% 红 |
| P95 延迟（按路由） | Prometheus | 哪条路由慢 |
| WS 活跃连接 | Prometheus | 长连接健康度 |
| 日志流 | Loki | 按 `app` 过滤，可搜关键词 |
| 日志量（按 app） | Loki | 归零 = 采集或服务断了 |

### 4.2 验收

```bash
# 指标两条都要在
docker exec agentforge-obs-prometheus-1 wget -qO- \
  'http://127.0.0.1:9090/api/v1/query?query=up%7Bsite%3D%22app%22%7D'
# 期望 app=agentforge-api / agentforge-ws 各一条，值 1

# 日志
docker exec agentforge-obs-loki-1 wget -qO- \
  'http://127.0.0.1:3100/loki/api/v1/label/app/values'
# 期望 ["agentforge-api","agentforge-ws"]
```

端到端：连打 20 次不存在的接口，Grafana 里应在数秒内看到 404 与日志量尖峰。

> 查询必须走容器内部。`authproxy` 只放行写入路径，从 3100/9091 查数据会得到 nginx 的 404，这是设计。

## 5. 踩的坑

| # | 现象 | 原因 | 处理 |
|---|---|---|---|
| 5.1 | Prometheus 反复重启 | `storage.tsdb.retention.*` 是**启动参数**，不是配置字段 | 移到 compose 的 `command` |
| 5.2 | 带凭据返回 500 | `htpasswd` 是 600 root，容器内 worker（uid 101）读不到 | `chown root:101` + `640` |
| 5.3 | 带凭据返回 401 | 密码文件结尾多了 `\n`（heredoc 写入） | 用 `printf` 写入 |
| 5.4 | 日志一条都没有 | `matches` 写成 `"_SYSTEMD_UNIT=a.service _SYSTEMD_UNIT=b.service"`，同一字段多条件是"与"，永远不成立 | 每个 unit 一个 source |
| 5.5 | 日志一条都没有 | `alloy` 不在 `systemd-journal` 组 | `usermod -aG` |
| 5.6 | 启动即失败 | `is_secret = true` 的 content 不能传给字符串函数 | 直接交给 `basic_auth` |

## 6. 结论

**六个坑里有四个是静默失败**——不报错、不告警，只是没有数据：

| 坑 | 会不会报错 |
|---|---|
| 5.4 `matches` 语义 | ❌ 静默 |
| 5.5 journal 权限 | ❌ 静默 |
| 5.2 htpasswd 权限 | ⚠️ 只在带凭据时 500 |
| 5.3 密码带换行 | ⚠️ 只表现为 401 |
| 5.1 配置字段 | ✅ 崩溃重启，日志可见 |
| 5.6 secret 类型 | ✅ 启动失败，日志可见 |

这直接决定了 Step 5 的重点：**"没有数据"必须被主动发现**。

现在的状态是"人去看 Grafana 才知道有没有数据"，这不够——采集断了应该告警，而不是等下次出事时才发现监控是空的。

## 7. 遗留

- **B 未接入**：B 上还没部署服务，装了 Alloy 也是空采集。等 B 有实例后再加一个 `ALLOY_INSTANCE=app-b`
- **没有告警**：无 5xx 告警、无"日志断流"告警、无"采集目标掉线"告警——全部留给 Step 5
- **查询只走容器**：目前查 Loki/Prometheus 要 `docker exec`，Grafana 之外没有便捷入口
- **P95 含运维端点**：`/healthz`、`/metrics`、`/readyz` 会污染延迟统计，接业务流量后需要在 PromQL 里排除
- **Trace 未做**：应用没有 OTel 埋点，本步只覆盖日志与指标
