# Step 5 安装手册：探针与告警

> 目标：从零到"故障能在 2 分钟内收到 Telegram 消息"，且消息数量可控。
> 本文把讨论后的最终形态写成可执行步骤；演进过程与取舍见 `step-05-alerting.md`。

## 0. 最终形态

```
Kuma（hub）
├── A 主机存活   TCP <A 的公网 IP>:22   ✅ 通知
├── api 登录     POST /auth/login       ✅ 通知
└── api 存活     GET  /healthz          ❌ 只展示

probe.sh（A）   保留，定时器停用，手工排查时用
```

三个观察点，两条通知，零额外脚本。

---

# 第一部分：Telegram 通知

## 1. 建 bot

Telegram → `@BotFather` → `/newbot` → 起名 → 拿到 token：

```
1234567890:AAHdqTcvCH1vGWJxfSeofSAs0K5PALDsaw
```

**先验 token**：

```bash
curl -s "https://api.telegram.org/bot<TOKEN>/getMe"
# 期望 {"ok":true,"result":{...}}
```

> 用根路径 `https://api.telegram.org` 判断可用性是错的——它可能返回 302。
> `getMe` 要求 TLS + 正确路由 + 有效 token，才是准的。

## 2. 拿 chat_id

把 bot 拉进群（或私聊），发一条消息，然后：

```bash
curl -s "https://api.telegram.org/bot<TOKEN>/getUpdates" | python3 -m json.tool | grep -A3 '"chat"'
```

- 私聊：`chat.id` 是正数
- 群：`chat.id` 是负数（`-100...`）

`getUpdates` 返回空数组 `[]` 说明还没收到消息；返回 `409` 说明设了 webhook。

## 3. 发一条

```bash
CHAT=-1001234567890
curl -s -X POST "https://api.telegram.org/bot<TOKEN>/sendMessage" \
  -H 'Content-Type: application/json' \
  -d "{\"chat_id\": \"$CHAT\", \"text\": \"连通性测试\"}"
```

`{"ok":true,...}` 即通。

> token 等于"用这个 bot 发消息的权限"，只存在 `600` 的文件里，不要进 git、不要贴聊天记录。
> 泄漏了就去 BotFather `/revoke` 换一个。

---

# 第二部分：Uptime Kuma

## 4. 部署

```bash
cd /opt/agentforge-src && sudo git pull
cd devops/uptime-kuma
sudo docker compose up -d --wait
sudo docker compose ps
```

访问（隧道）：

```powershell
ssh -i $HOME\.ssh\agentforge_key -N -L 3001:127.0.0.1:3001 root@<hub>
```

浏览器 `http://127.0.0.1:3001` → 首次进入建管理员账号。

## 5. 通知渠道

设置 → 通知 → 新建 → 类型选 **Telegram**：

| 字段 | 值 |
|---|---|
| Bot Token | 第 1 步拿到的 token |
| Chat ID | 第 2 步拿到的 id |

点「测试」，手机上应该立刻收到。

## 6. 三个监控项

### ① A 主机存活（TCP）

| 字段 | 值 |
|---|---|
| 类型 | **TCP Port** |
| 友好名称 | `A 主机存活` |
| 主机名 | A 的**公网 IP** |
| 端口 | `22` |
| 心跳间隔 | 60 秒 |
| 重试 | 2 |
| 通知 | ✅ 挂上第 5 步的渠道 |

**为什么用公网 IP 不用 wg 地址**：走 wg 的话隧道本身出问题也会红，就分不清"机器挂了"还是"隧道断了"。公网 IP 测的是机器本身。

### ② api 登录（HTTP POST + 关键字）

| 字段 | 值 |
|---|---|
| 类型 | **HTTP(s) - Keyword** |
| 友好名称 | `api 登录` |
| URL | `https://<域名>/api/v1/auth/login` |
| 方法 | **POST** |
| 请求体 | `{"email":"probe@agentforge.local","password":"<探测账号密码>"}` |
| **请求头** | `{"Content-Type":"application/json"}` |
| 关键字 | `token` |
| 心跳间隔 | 60 秒 |
| 重试 | 2 |
| 通知 | ✅ |

⚠️ **请求头必须是 JSON 对象**，直接填 `application/json` 会报
`请求头不是有效的 JSON: Unexpected token 'a'`。

### ③ api 存活（HTTP GET）

| 字段 | 值 |
|---|---|
| 类型 | HTTP(s) |
| URL | `https://<域名>/healthz` |
| 心跳间隔 | 30 秒 |
| 通知 | ❌ 不挂 |

healthz 红的时候 login 必然也红，两条都报就是重复。

## 7. 探测账号

需要一个真实账号，否则 login 监控会一直红：

```bash
curl -s -X POST https://<域名>/api/v1/auth/register \
  -H 'Content-Type: application/json' \
  -d '{"email":"probe@agentforge.local","password":"<强密码>"}'
```

**用专用账号**，不要用管理员：改密码时探测不会静默失效，失败登录也不像被攻击。

登录限流是 10 次/分钟/IP，Kuma 从 hub 每分钟 1 次，占 1/10，安全。

---

# 第三部分：加固

## 8. 22 对公网开放的代价

| 后果 | 缓解 |
|---|---|
| 大量 `Failed password for invalid user` 日志 | fail2ban |
| 审计日志被刷爆 | 同上报 |

```bash
sudo apt install -y fail2ban
sudo tee /etc/fail2ban/jail.d/sshd.local >/dev/null <<'EOF'
[sshd]
enabled  = true
maxretry = 3
findtime = 10m
bantime  = 1h
EOF
sudo systemctl enable --now fail2ban
sudo fail2ban-client status sshd
```

前提是密钥登录已经生效（Step 1），否则 fail2ban 只是拖慢爆破，不解决问题。

---

# 第四部分：验收

## 9. 三条监控

| 检查 | 期望 |
|---|---|
| `A 主机存活` | 绿 |
| `api 登录` | 绿，且「手动测试」立即通过 |
| `api 存活` | 绿 |

## 10. 演练：停服务

```bash
# A 上
sudo systemctl stop agentforge-api
```

**2 分钟内**收到：

```
🔴 api 登录 已宕机
🔴 api 存活 已宕机
```

（主机存活仍是绿的——机器还活着，这是正确行为。）

```bash
sudo systemctl start agentforge-api
```

**1 分钟内**收到恢复通知。

## 11. 演练：主机不可达

不好真断电，用改端口模拟：

```bash
# Kuma 里把「A 主机存活」的端口临时改成 2222
```

应该只有这一条变红，另外两条（HTTP）取决于是否真的断开——如果只改端口，HTTP 仍绿，说明**三条监控互相独立**，这正是分层的目的。

改回来恢复。

## 12. 验收表

| 项 | 期望 |
|---|---|
| 停 api 后 | 恰好 2 条宕机消息（login + healthz） |
| 恢复后 | 恰好 2 条恢复消息 |
| 主机监控 | 全程绿（证明层级划分正确） |
| 消息延迟 | ≤2 分钟 |
| 22 公网可达 | 从外部 `nc -vz <IP> 22` 通 |

---

# 第五部分：故障速查

| 症状 | 原因 |
|---|---|
| `请求头不是有效的 JSON` | 填了裸值，要 `{"Content-Type":"application/json"}` |
| login 监控 401 | 探测账号密码错，或账号不存在 |
| login 监控 429 | 间隔太短，撞了自己的限流（10 次/分钟/IP） |
| login 监控 400 | 请求体不是合法 JSON |
| healthz 502 | Nginx 连不上 API，`systemctl status agentforge-api` |
| Telegram 收不到 | 通知渠道没挂到监控项上；或 token/chat_id 错 |
| 主机监控红但服务绿 | 22 端口被封；检查安全组与 ufw |
| `getUpdates` 返回空 | bot 还没收到过消息，先发一条 |
| `getUpdates` 返回 409 | 设了 webhook，先 `deleteWebhook` |

---

# 附：probe.sh 的定位

脚本保留在 `devops/scripts/agentforge-probe.sh`，但**定时器已停用**：

```bash
sudo systemctl disable --now agentforge-probe.timer
```

它的价值变成"手工排查工具"：

```bash
sudo /usr/local/sbin/agentforge-probe --verbose
```

一次跑完就绪、业务、hub 可达三项，比逐个 curl 快。

想恢复定时运行：

```bash
sudo systemctl enable --now agentforge-probe.timer
```
