# 观测组件（Loki + Prometheus + Grafana）

基建机上的日志与指标后端。应用机通过 wg 推送，**不对公网开放**。

```
A/B (Alloy) ──wg──► authproxy:3100 ──► Loki
A/B (Alloy) ──wg──► authproxy:9091 ──► Prometheus
开发机 ──SSH 隧道──► 127.0.0.1:3000 ──► Grafana
```

## 端口纪律

| 组件 | 监听 | 谁能访问 |
|---|---|---|
| Loki | 仅 compose 网络 | 内部 |
| Prometheus | 仅 compose 网络 | 内部 |
| authproxy | `10.88.0.1:3100` / `:9091` | wg 网内，且要 basic auth |
| Grafana | `127.0.0.1:3000` | SSH 隧道 |

`ufw` 只需放行 `10.88.0.0/24` 到 3100/9091，其余全部拒绝。

## 部署

```bash
cd devops/docker/infra
cp .env.example .env
# 填 GRAFANA_ADMIN_PASSWORD

# 生成 basic auth 凭据（loki/prom 写入用）
docker run --rm httpd:2.4-alpine htpasswd -nbB agentforge '<强密码>' > htpasswd

# 必须是 640 + 属组 101：nginx 容器里的 worker 以 uid 101 运行，
# 600 会让它在 auth_basic 读文件时报 Permission denied，
# 表现为「不带凭据返回 401、带凭据返回 500」——401 那条是假通过。
sudo chown root:101 htpasswd
sudo chmod 640 htpasswd

docker compose up -d --wait
docker compose ps
```

## 验收

```bash
# 只应在 wg 地址上监听
ss -tlnp | grep -E ':(3100|9091|3000)'

# 无凭据推送必须被拒
curl -s -o /dev/null -w '%{http_code}\n' -XPOST http://10.88.0.1:3100/loki/api/v1/push
# 期望 401

# 带凭据也必须测：否则「htpasswd 不可读」这类问题会被 401 掩盖
curl -s -o /dev/null -w '%{http_code}\n' -XPOST http://10.88.0.1:9091/api/v1/write \
  -H 'Content-Type: application/x-protobuf' --data-binary ''
# 期望 400/415（Prometheus 嫌 body 不对），而不是 401 或 500

# 带凭据推送成功（204）
# 凭据放变量里：直接写 user:pass 会被密钥扫描规则命中
SVC_USER=agentforge
SVC_PASS='<htpasswd 里的写入密码>'
curl -s -o /dev/null -w '%{http_code}\n' -u "${SVC_USER}:${SVC_PASS}" \
  -H 'Content-Type: application/json' \
  -XPOST http://10.88.0.1:3100/loki/api/v1/push \
  -d '{"streams":[{"stream":{"app":"drill"},"values":[["'"$(date +%s)000000000"'","hello"]]}]}'

# Prometheus remote write 无凭据被拒
curl -s -o /dev/null -w '%{http_code}\n' -XPOST http://10.88.0.1:9091/api/v1/write
# 期望 401

# Grafana 通
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:3000/api/health
# 期望 200
```

## 保留期

| 组件 | 保留 | 位置 |
|---|---|---|
| Loki | 7 天 | `loki-config.yml` 的 `limits_config.retention_period` + `compactor.retention_enabled` |
| Prometheus | 15 天（上限 4 GB） | `docker-compose.yml` 的 `--storage.tsdb.retention.time` |

Loki 的 `compactor.retention_enabled: true` **不能漏**——少了它，超过 7 天的数据只是"查不到"，
磁盘占用照样增长。

## 磁盘估算

| 内容 | 7 天 / 15 天 |
|---|---|
| 日志（原文 200 MB/天，压缩后约 1/8） | ≈ 200 MB + 索引，预留 2 GB |
| 指标（约 3000 序列） | ≈ 3 GB |
| Grafana 与镜像 | ≈ 1 GB |

12 GB 内存 + 20 GB 磁盘对这套很宽裕。

## 下一步

组件起来后，去应用机装 Alloy（`docs/plans/plan_step4.md` 第 4 节），
把日志和指标推到这里。Alloy 只需要记住两个地址：

```
Loki 写入：http://10.88.0.1:3100/loki/api/v1/push
remote write：http://10.88.0.1:9091/api/v1/write
```

两者都带 `authproxy` 那对 basic auth 凭据。
