# 应用机采集（Grafana Alloy）

A/B 上各装一个 Alloy，把日志和指标推到基建。

```
journald ──► Alloy ──wg──► authproxy:3100 ──► Loki
127.0.0.1:55556/metrics ──► Alloy ──wg──► authproxy:9091 ──► Prometheus
127.0.0.1:18091/metrics ──┘
```

## 为什么是这两个来源

| 来源 | 原因 |
|---|---|
| **journald** | 两个服务由 systemd 托管，slog 输出到 stdout，没有落盘日志文件 |
| **管理端口** | Step 2 把 `/metrics` 从公网挪到了管理端口，只对本机开放；Alloy 在同机，抓回环即可 |

所以**不需要**为了采集去开放任何新端口。

## 两个前置条件

1. **alloy 用户要能读 journal**

   ```bash
   sudo usermod -aG systemd-journal alloy
   ```

   不加这一步，日志一条都采不到，而且不会报错——只是永远没有数据。

2. **每个 unit 一个 journal source**

   systemd 的 matcher 在**同一字段上多个条件取"与"**。
   写成 `"_SYSTEMD_UNIT=a.service _SYSTEMD_UNIT=b.service"` 等价于"同时等于两个"，
   永远不成立。要"或"必须拆成两个 `loki.source.journal`。

## 安装

```bash
# 取二进制（版本以 https://github.com/grafana/alloy/releases 为准）
cd /tmp
curl -fsSLO https://github.com/grafana/alloy/releases/latest/download/alloy-linux-amd64.zip
unzip -o alloy-linux-amd64.zip
sudo install -m 755 alloy-linux-amd64 /usr/local/bin/alloy

sudo useradd --system --home /var/lib/alloy --shell /usr/sbin/nologin alloy 2>/dev/null || true
sudo install -d -m 755 -o alloy -g alloy /var/lib/alloy
sudo install -d -m 750 -o root -g alloy /etc/alloy
```

## 配置

```bash
sudo install -m 640 -o root -g alloy devops/alloy/config.alloy /etc/alloy/config.alloy

sudo tee /etc/agentforge/alloy.env >/dev/null <<'EOF'
ALLOY_INSTANCE=app-a
ALLOY_API_MGMT=127.0.0.1:55556
ALLOY_WS_MGMT=127.0.0.1:18091
EOF
sudo chmod 600 /etc/agentforge/alloy.env
```

凭据单独一个文件，只放密码：

```bash
# 必须用 printf，不能用 tee/heredoc：后者会多一个结尾换行，
# Alloy 把文件内容当 secret 直接用作密码，多一个 \n 就是 401。
printf '%s' '<基建上 htpasswd 生成时那个密码>' \
  | sudo tee /etc/agentforge/obs.password >/dev/null
sudo chown root:alloy /etc/agentforge/obs.password
sudo chmod 640 /etc/agentforge/obs.password

# 确认结尾没有 \n
sudo od -c /etc/agentforge/obs.password | tail -2
```

> `instance` 和两个端口**每台机器不同**（A 的 ws 管理端口是 18091，B 可能是 8091）。
> 端口填错的表现是 `up=0`，日志照常推送——这类"一半好一半坏"最容易漏。

## systemd

```ini
# /etc/systemd/system/alloy.service
[Unit]
Description=Grafana Alloy
After=network-online.target
Wants=network-online.target

[Service]
User=alloy
Group=alloy
EnvironmentFile=/etc/agentforge/alloy.env
ExecStart=/usr/local/bin/alloy run /etc/alloy/config.alloy \
  --storage.path=/var/lib/alloy/data \
  --server.http.listen-addr=127.0.0.1:12345
Restart=on-failure
RestartSec=5
NoNewPrivileges=yes
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
ReadWritePaths=/var/lib/alloy

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now alloy
systemctl status alloy --no-pager | head -5
```

`--server.http.listen-addr=127.0.0.1:12345` 是 Alloy 自己的管理界面，绑回环，不对外。

## 验收

**应用机上**：

```bash
sudo journalctl -u alloy -n 30 --no-pager | grep -iE 'error|warn|started'
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:12345/-/ready   # 200
```

**基建设**：

`authproxy` 只放行 `push` 与 `write` 两个路径，其余一律 404——查询不该从写入端口进来。
所以验收要在容器内部做，不要走 3100/9091：

```bash
# 日志：有没有 app=agentforge 这个 label
docker exec agentforge-obs-loki-1 wget -qO- \
  'http://127.0.0.1:3100/loki/api/v1/label/app/values'
# 期望 {"status":"success","data":["agentforge"]}

# 日志：最近几条
docker exec agentforge-obs-loki-1 wget -qO- \
  'http://127.0.0.1:3100/loki/api/v1/query_range?query=%7Bapp%3D%22agentforge%22%7D&limit=5'

# 指标：抓取目标是否在
docker exec agentforge-obs-prometheus-1 wget -qO- \
  'http://127.0.0.1:9090/api/v1/query?query=up%7Bsite%3D%22app%22%7D' | head -c 400
# 期望两个 target，value 为 1；空结果表示 Alloy 还没推上来
```

> `curl -u ... http://10.88.0.1:3100/loki/api/v1/label/app/values` 会返回 nginx 的 404，
> 这是预期行为，不是故障。

## 常见问题

| 现象 | 原因 |
|---|---|
| 日志没有 | `matches` 的 unit 名写错；或服务日志不在 journald（检查 unit 的 `StandardOutput`） |
| 指标 `up=0` | `ALLOY_API_MGMT` / `ALLOY_WS_MGMT` 端口与该方法实际监听不一致 |
| 401 | `obs.password` 内容与基建 htpasswd 不一致（多了换行也可能） |
| 连接超时 | A/B 的 ufw 未放行到 hub 的 **出站**？一般出站默认允许；先 `curl -v http://10.88.0.1:3100/ready` |
| Alloy 起不来 | 配置语法错，`journalctl -u alloy -n 50` 会指到具体行 |
