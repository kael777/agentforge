# Step 4 安装手册（一次性通过版）

> 目标：从零到"Grafana 里能看到日志和指标"，不需要中途排错。
> 这份文档把之前踩过的坑**前置成步骤**，凡是标了 ⚠️ 的地方都不要省略。
>
> 组件：Loki（日志）+ Prometheus（指标）+ Grafana（看板）+ nginx 认证反代，装在基建机；
> Alloy 装在应用机。

## 0. 前置检查

**基建机**：

```bash
# wg 已就绪，且自己能 ping 到应用机
sudo wg show
ping -c 2 <app-a>

# Docker 可用
docker version --format '{{.Server.Version}}'

# 三个端口没被占（宝塔的 nginx 占 80/443，不冲突）
ss -tlnp | grep -E ':(3100|9091|3000)\b' || echo "端口空闲"
```

**应用机（A）**：

```bash
# 两个服务在跑
systemctl is-active agentforge-api agentforge-ws

# 记住这两个端口，后面要填
grep -E '^(MANAGEMENT_ADDR|WS_MANAGEMENT_ADDR)' /etc/agentforge/api.env /etc/agentforge/ws.env
```

期望看到类似：

```
/etc/agentforge/api.env:MANAGEMENT_ADDR=127.0.0.1:55556
/etc/agentforge/ws.env:WS_MANAGEMENT_ADDR=127.0.0.1:18091
```

> ⚠️ 这两个端口**每台机器可能不同**（8090 被占用时会改成 18090/18091）。
> 不要在配置里照抄别的机器，以 `ss -tlnp` 的实际输出为准。

---

# 第一部分：基建机（Hub）

## 1. 取配置

```bash
cd /opt
sudo git clone --depth 1 https://github.com/kael777/agentforge.git agentforge-src
cd agentforge-src/devops/docker/infra
```

## 2. 生成配置与凭据

```bash
cp .env.example .env
sudo sed -i "s|^GRAFANA_ADMIN_PASSWORD=.*|GRAFANA_ADMIN_PASSWORD='<Grafana 密码>'|" .env
```

生成 basic auth 凭据：

```bash
docker run --rm httpd:2.4-alpine htpasswd -nbB agentforge '<写入密码>' > htpasswd

# ⚠️ 必须是 640 + 属组 101。
# 容器里的 nginx worker 以 uid 101 运行，600 会让它在 auth_basic 读文件时报
# Permission denied，表现为「不带凭据 401、带凭据 500」。
sudo chown root:101 htpasswd
sudo chmod 640 htpasswd

ls -l htpasswd        # 期望 -rw-r----- 1 root 101
cat htpasswd | cut -d: -f1   # 期望 agentforge
```

把 `htpasswd` 里那个密码记下来，应用机要用。

## 3. 放行 wg 网段

```bash
sudo ufw allow from 10.88.0.0/24 to any port 3100 proto tcp comment 'loki push'
sudo ufw allow from 10.88.0.0/24 to any port 9091 proto tcp comment 'prom remote write'
sudo ufw status | grep -E '3100|9091'
```

> 云安全组同样处理。Grafana 的 3000 不放行——只走 SSH 隧道。

## 4. 启动

```bash
sudo docker compose up -d --wait
sudo docker compose ps
```

期望四个服务 `running`，其中 loki 与 prometheus 带 `(healthy)`。

> ⚠️ 如果 prometheus 反复重启，看一眼日志：
> `docker compose logs --tail=20 prometheus`。
> 配置里的 `storage.tsdb.retention.*` 是**启动参数**不是配置字段，
> 已在本仓库修好，但如果你手改了 `prometheus.yml` 要注意。

## 5. Hub 验收（五条，全部要过）

```bash
# ① 只应在 wg 地址与回环上监听
ss -tlnp | grep -E ':(3100|9091|3000)'
# 期望：<hub>:3100、<hub>:9091、127.0.0.1:3000

# 凭据放在变量里：直接写 user:pass 会被密钥扫描规则命中
SVC_USER=agentforge
WRONG_PASS='definitely-not-the-password'
RIGHT_PASS='<htpasswd 里的写入密码>'

# ② 无凭据 → 401
curl -s -o /dev/null -w '无凭据   -> %{http_code}\n' -XPOST http://<hub>:9091/api/v1/write

# ③ 错误凭据 → 401
curl -s -o /dev/null -w '错误凭据 -> %{http_code}\n' \
  -u "${SVC_USER}:${WRONG_PASS}" -XPOST http://<hub>:9091/api/v1/write

# ④ 正确凭据 → 400 或 415（不是 401/500）
curl -s -o /dev/null -w '正确凭据 -> %{http_code}\n' \
  -u "${SVC_USER}:${RIGHT_PASS}" -XPOST http://<hub>:9091/api/v1/write

# ⑤ Grafana 健康
curl -s -o /dev/null -w 'grafana  -> %{http_code}\n' http://127.0.0.1:3000/api/health
```

⚠️ **② 和 ③ 通过不代表认证没问题**。nginx 对无凭据/错凭据直接发 challenge，可能根本不读密码文件。
**只有 ④ 能证明"文件可读、密码正确、转发通"**。

---

# 第二部分：应用机 A

## 6. 安装 Alloy

```bash
cd /tmp
curl -fsSLO https://github.com/grafana/alloy/releases/latest/download/alloy-linux-amd64.zip
unzip -o alloy-linux-amd64.zip
sudo install -m 755 alloy-linux-amd64 /usr/local/bin/alloy
alloy --version
```

## 7. 账号与目录

```bash
sudo useradd --system --home /var/lib/alloy --shell /usr/sbin/nologin alloy 2>/dev/null || true
sudo install -d -m 755 -o alloy -g alloy /var/lib/alloy
sudo install -d -m 750 -o root -g alloy /etc/alloy

# ⚠️ 这一步漏了会「日志一条都采不到，而且不报错」
sudo usermod -aG systemd-journal alloy
groups alloy        # 期望包含 systemd-journal
```

## 8. 三份配置

**① 采集配置**（从 Windows 传过去，或从仓库复制）

```powershell
scp devops\alloy\config.alloy root@<A 公网 IP>:/tmp/
```

```bash
sudo install -m 640 -o root -g alloy /tmp/config.alloy /etc/alloy/config.alloy
```

**② 实例信息**（端口按第 0 步查到的实际值填）

```bash
sudo tee /etc/agentforge/alloy.env >/dev/null <<'EOF'
ALLOY_INSTANCE=app-a
ALLOY_API_MGMT=127.0.0.1:55556
ALLOY_WS_MGMT=127.0.0.1:18091
EOF
sudo chmod 600 /etc/agentforge/alloy.env
```

⚠️ `ALLOY_WS_MGMT` 填错的表现是 **日志正常、指标 `up=0`**——一半好一半坏，最难查。
填完对照一次：

```bash
ss -tlnp | grep -E ':(55556|18091)'
```

**③ 密码**（必须是 `printf`，不能 `tee`/`heredoc`）

```bash
printf '%s' '<基建上 htpasswd 的密码>' | sudo tee /etc/agentforge/obs.password >/dev/null
sudo chown root:alloy /etc/agentforge/obs.password
sudo chmod 640 /etc/agentforge/obs.password

# ⚠️ 确认结尾没有换行，否则 Alloy 会把 "密码\n" 发出去 → 401
sudo od -c /etc/agentforge/obs.password | tail -2
```

## 9. systemd

```bash
sudo tee /etc/systemd/system/alloy.service >/dev/null <<'EOF'
[Unit]
Description=Grafana Alloy
After=network-online.target
Wants=network-online.target

[Service]
User=alloy
Group=alloy
EnvironmentFile=/etc/agentforge/alloy.env
ExecStart=/usr/local/bin/alloy run /etc/alloy/config.alloy --storage.path=/var/lib/alloy/data --server.http.listen-addr=127.0.0.1:12345
Restart=on-failure
RestartSec=5
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
ReadWritePaths=/var/lib/alloy

[Install]
WantedBy=multi-user.target
EOF

sudo systemctl daemon-reload
sudo systemctl enable --now alloy
sleep 5
systemctl status alloy --no-pager | head -6
sudo journalctl -u alloy -n 20 --no-pager | grep -iE 'error|warn' || echo "无报错"
```

## 10. 应用机验收

```bash
curl -s -o /dev/null -w 'alloy ready -> %{http_code}\n' http://127.0.0.1:12345/-/ready
```

---

# 第三部分：回到 Hub 确认数据

## 11. 指标

```bash
sudo docker exec agentforge-obs-prometheus-1 wget -qO- \
  'http://127.0.0.1:9090/api/v1/query?query=up%7Bsite%3D%22app%22%7D'
```

期望**两条**，各带 `"value":[...,"1"]`：

```
app=agentforge-api  job=prometheus.scrape.api_mgmt  instance=app-a
app=agentforge-ws   job=prometheus.scrape.ws_mgmt   instance=app-a
```

只有一条 → 另一个管理端口填错了，回第 8 步。

## 12. 日志

```bash
# ws 空闲时不会产生日志，先制造一条
sudo systemctl restart agentforge-ws
sleep 10

sudo docker exec agentforge-obs-loki-1 wget -qO- \
  'http://127.0.0.1:3100/loki/api/v1/label/app/values'
```

期望：

```json
{"status":"success","data":["agentforge-api","agentforge-ws"]}
```

> 只有 `agentforge-api` 是正常的——`label` 在**有日志到达后**才出现，ws 空闲就还没有。
> 别急着改配置，先看 `journalctl -u agentforge-ws --since "1 hour ago" | wc -l`。

## 13. 看板

```powershell
# 开发机
ssh -i $HOME\.ssh\agentforge_key -N -L 3000:127.0.0.1:3000 root@<Hub 公网 IP>
```

浏览器 `http://127.0.0.1:3000` → `admin` + Grafana 密码
→ **Dashboards → AgentForge → AgentForge 总览**

六个面板：请求速率、5xx 比例、P95 延迟、WS 活跃连接、日志流、日志量。

## 14. 端到端验收

```bash
# 应用机上打 20 次不存在的接口
for i in $(seq 1 20); do
  curl -s -o /dev/null -H 'Host: <域名>' http://127.0.0.1/api/v1/nonexistent
done
```

Grafana 的日志面板搜 `nonexistent`，应在**数秒内**出现对应条目，日志量面板出现尖峰。

---

# 第四部分：应用机 B（可选）

只有当 B 上**已经部署了服务**时才做。否则装了也是空采集。

步骤与 A 完全一致，改两处：

| 项 | A | B |
|---|---|---|
| `ALLOY_INSTANCE` | `app-a` | `app-b` |
| 两个管理端口 | 按 A 实际值 | **按 B 实际值**（不一定和 A 相同） |

装完在 Hub 上确认 `instance` 变成两个：

```bash
sudo docker exec agentforge-obs-prometheus-1 wget -qO- \
  'http://127.0.0.1:9090/api/v1/query?query=up%7Bsite%3D%22app%22%7D' | grep -o '"instance":"[^"]*"'
```

---

# 第五部分：故障速查

按**症状**查，不用读全文。

| 症状 | 最可能的原因 | 处理 |
|---|---|---|
| prometheus 反复重启 | 配置里有 `retention` 字段 | 只留启动参数，见 `prometheus.yml` 注释 |
| 带凭据 500 | `htpasswd` 权限不是 640/属组不是 101 | `chown root:101` + `640` |
| 带凭据 401 | 密码文件结尾有换行 | 用 `printf` 重写 |
| Alloy 启动即失败，`secrets may not be converted` | 对 `is_secret` 的 content 用了字符串函数 | 直接交给 `basic_auth` |
| Alloy 启动即失败，其他语法错 | 配置文件不完整 | `journalctl -u alloy -n 50` |
| 指标 `up=0` 或只有一条 | `ALLOY_*_MGMT` 端口与实际监听不一致 | `ss -tlnp` 对照后改 `alloy.env` |
| 一条日志都没有，也不报错 | ① 不在 `systemd-journal` 组 ② `matches` 写成了多条件 | 见第 7、8 步 |
| 日志有、指标没有 | 密码或端口问题（两者共用同一份凭据） | 先查 ④ 那条认证测试 |
| 查 Loki 得到 nginx 404 | 正常：写入端口不放行查询 | 用 `docker exec` 在容器内查 |
| Grafana 面板 "Datasource not found" | 数据源 uid 未固定 | 本仓库已设 `uid: prometheus` / `uid: loki` |

---

# 附录：每条"奇怪步骤"的原因

| 步骤 | 为什么必须这样 |
|---|---|
| `htpasswd` 640 + 属组 101 | 容器内 nginx worker 是 uid 101，600 读不到 |
| `printf` 而不是 `tee` | heredoc 会多一个 `\n`，密码变成 `密码\n` |
| `usermod -aG systemd-journal` | journald 文件只对该组可读；不做则**静默无数据** |
| 每个 unit 一个 journal source | systemd 同一字段多条件是"与"，不是"或" |
| 保留期写在 `command` 里 | `storage.tsdb.retention.*` 是启动参数，不是配置字段 |
| 数据源写死 `uid` | 否则 Grafana 生成随机 uid，看板找不到数据源 |
| 认证要测三条 | 无凭据的 401 不读密码文件，是"假通过" |
| 查询走 `docker exec` | 反代只放行写入路径，其余 404 是设计 |
