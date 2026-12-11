# Step 3：把服务部署上线（手工 → 固化）

> 日期：2026-11-13 ｜ 环境：生产机 A（Ubuntu 24.04 + 宝塔 Nginx + MySQL 8.0）
> 状态：3.1～3.5 完成；3.6（编排）见 [step-03-pipewright.md](./step-03-pipewright.md)

## 0. 这一步做什么

Step 1 把三台机器连成网、Step 2 让代码具备安全基线，**Step 3 是把代码真的跑起来，并且让"下一次发布"不再靠手敲**。

六个小步，前五步是手工路径，第六步才交给编排平台：

| 小步 | 内容 | 产物 | 状态 |
|---|---|---|---|
| 3.1 | 数据库 | MySQL 实例 + 库 + 应用账号 | ✅ |
| 3.2 | 发布目录与进程托管 | `/srv/agentforge/releases/<ts>` + `current` 软链 + 两个 systemd unit | ✅ |
| 3.3 | 入口与 TLS | Nginx 反代 `/api` `/ws` + 静态资源 + 证书 | ✅ |
| 3.4 | 端到端验收 | 注册登录、WebSocket 全链路、限流、负向检查 | ✅ |
| 3.5 | 固化发布脚本 | `agentforge-release`（校验、切流、回滚、清理） | ✅ |
| 3.6 | 编排平台 | Pipewright：触发、审批、通知 | ✅ 演练环境 |

关键原则：**先手工做一遍，看清所有坑，再固化成脚本**。反过来做的话，出问题时分不清是流水线还是部署脚本。

## 1. 数据库（3.1）

服务器预装了宝塔，MySQL 8.0 由面板管理，不用另装。

```bash
# 建库与账号（宝塔面板 → 数据库，或命令行）
mysql -uroot -p <<'SQL'
CREATE DATABASE IF NOT EXISTS agentforge CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci;
CREATE USER IF NOT EXISTS 'agentforge'@'127.0.0.1' IDENTIFIED BY '<强密码>';
GRANT ALL PRIVILEGES ON agentforge.* TO 'agentforge'@'127.0.0.1';
FLUSH PRIVILEGES;
SQL
```

监听地址收敛到回环（宝塔默认 `0.0.0.0`）：

```bash
sudo sed -i '/^\[mysqld\]/a bind-address = 127.0.0.1' /etc/my.cnf
sudo systemctl restart mysqld
ss -tlnp | grep 3306      # 期望只有 127.0.0.1:3306
```

`GRANT ALL` 是必要的：`migrate` 要建表（DDL），现阶段迁移和运行共用一个 DSN。
拆分账号（迁移账号带 DDL、运行账号只有 DML）记在遗留里。

## 2. 发布目录与进程托管（3.2）

### 2.1 打包

```powershell
# 开发机
.\devops\scripts\build.bat linux amd64 pack
# 产出 dist/agentforge_<版本>_linux_amd64.tar.gz 与同名 .sha256
```

包里是 `api`、`migrate`、`ws` 三个二进制加 `deploy/{env,nginx,systemd}`。

### 2.2 目录布局

```
/srv/agentforge/
├── incoming/          # 临时解包区，用完即空
├── releases/
│   └── 20261113-081146/
└── current -> releases/20261113-081146
```

```bash
sudo adduser --system --group --home /srv/agentforge --shell /usr/sbin/nologin agentforge
sudo install -d -o agentforge -g agentforge /srv/agentforge/{incoming,releases}
sudo install -d /etc/agentforge

sudo tar -xzf /tmp/agentforge_<版本>_linux_amd64.tar.gz -C /srv/agentforge/incoming
TS=$(date -u +%Y%m%d-%H%M%S)
sudo mv /srv/agentforge/incoming "/srv/agentforge/releases/$TS"
sudo ln -sfn "/srv/agentforge/releases/$TS" /srv/agentforge/current
sudo chown -R agentforge:agentforge /srv/agentforge
sudo chmod +x /srv/agentforge/current/{api,migrate,ws}
```

> `tar -C` 不会创建目标目录，`mv` 也不会创建父目录。这两处都踩过，报错是
> `Cannot open: No such file or directory`。

### 2.3 配置

`/etc/agentforge/api.env`：

```ini
APP_ENV=production
SERVICE_NAME=agentforge-api
HTTP_ADDR=127.0.0.1:55555
MANAGEMENT_ADDR=127.0.0.1:55556
HTTP_ALLOWED_ORIGINS=https://<域名>
DATABASE_DSN="agentforge:<密码>@tcp(127.0.0.1:3306)/agentforge?charset=utf8mb4&parseTime=True&loc=UTC"
JWT_SECRET=<随机>
JWT_ISSUER=agentforge-api
JWT_AUDIENCE=agentforge-web
WS_TICKET_SECRET=<与 ws 相同>
WS_TICKET_ISSUER=agentforge-api
WS_TICKET_AUDIENCE=agentforge-ws
SHUTDOWN_TIMEOUT=10s
```

`/etc/agentforge/ws.env`：

```ini
APP_ENV=production
SERVICE_NAME=agentforge-ws
WS_ADDR=127.0.0.1:18090
WS_MANAGEMENT_ADDR=127.0.0.1:18091
WS_ALLOWED_ORIGINS=https://<域名>
WS_TICKET_SECRET=<与 api 相同>
WS_TICKET_ISSUER=agentforge-api
WS_TICKET_AUDIENCE=agentforge-ws
SHUTDOWN_TIMEOUT=20s
```

两个要点：

- **DSN 必须加引号**。值里有 `(` 和 `&`，手工 `set -a; . file` 加载时裸写会被 bash 当语法错误。
- **端口可以偏离默认值**。这台机器 8090 被别的程序占用，ws 改用 18090/18091，Nginx 反代跟着改。

```bash
sudo chmod 600 /etc/agentforge/{api,ws}.env
```

### 2.4 迁移与启动

```bash
sudo bash -c 'set -a; . /etc/agentforge/api.env; set +a; /srv/agentforge/current/migrate'

sudo cp /srv/agentforge/current/deploy/systemd/*.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now agentforge-api agentforge-ws
```

验收：

```bash
curl -s http://127.0.0.1:55555/healthz; echo          # {"status":"ok"}
curl -s http://127.0.0.1:55556/readyz;  echo          # {"checks":{"database":"ok"},...}
curl -s http://127.0.0.1:18090/healthz; echo
curl -s http://127.0.0.1:18091/readyz;  echo

ss -tlnp | grep -E ':(55555|55556|18090|18091)'        # 四个都必须是 127.0.0.1
```

## 3. 入口与 TLS（3.3）

### 3.1 前端产物

```powershell
cd frontend\web; npm ci; npm run build
tar -czf ..\..\dist\web-dist.tar.gz -C dist .
scp ..\..\dist\web-dist.tar.gz app-a:/tmp/
```

```bash
sudo install -d -o agentforge -g agentforge /srv/agentforge/current/web/dist
sudo tar -xzf /tmp/web-dist.tar.gz -C /srv/agentforge/current/web/dist
```

前端用相对路径（`VITE_API_BASE_URL` 为空），同域直接走 `/api`，不需要额外配置。

### 3.2 Nginx

宝塔的 Nginx 与官方包有两处不同：配置在 `/www/server/panel/vhost/nginx/`，
且**没有 `proxy_params` 文件**。项目配置因此不使用任何 `include`，安全头直接内联。

```bash
CONF=/www/server/panel/vhost/nginx/<站点>.conf
sudo cp /srv/agentforge/current/deploy/nginx/agentforge.conf "$CONF"

sudo sed -i 's|server_name app.example.com;|server_name <域名>;|' "$CONF"
sudo sed -i 's|127.0.0.1:8090;|127.0.0.1:18090;|' "$CONF"

sudo nginx -t && sudo nginx -s reload
```

配置里三处设计值得记：

| 设计 | 原因 |
|---|---|
| 安全头只在 `server` 级写一次 | `location` 里一旦出现 `add_header`，就**不再继承**父级的 |
| `/assets/` 用 `^~` 前缀 | 压过面板自带的 `location ~* \.(js\|css)$`，否则被套上 12 小时缓存 |
| `/readyz` `/metrics` `/version` 显式 `return 404` | 否则请求落进 SPA 兜底，返回 200 和 HTML，看起来"端点存在" |

### 3.3 TLS

DNS 直连源站，用 Let's Encrypt：

```bash
sudo certbot --nginx -d <域名> --redirect --agree-tos -m <邮箱>
sudo certbot renew --dry-run
```

## 4. 端到端验收（3.4）

```bash
# 公网入口
curl -s https://<域名>/healthz
curl -sI https://<域名>/ | head -5

# 管理端点必须不可达
for p in readyz metrics version; do
  printf '%-8s %s\n' "$p" "$(curl -s -o /dev/null -w '%{http_code}' https://<域名>/$p)"
done
```

| 检查 | 结果 |
|---|---|
| `/healthz` | `{"status":"ok"}` |
| `/` 响应头 | CSP、X-Frame-Options、nosniff、Referrer-Policy、HSTS 齐全；`Cache-Control: no-cache` |
| `/readyz` `/metrics` `/version` | 均 404 |
| 注册 → 登录 → `/users/me` | 201 / token / 返回本人邮箱 |
| 无 token 访问受保护接口 | 401 |
| 登录限流 | 连发后返回 429 |
| WebSocket 全链路 | 取票、订阅、广播、心跳、错误帧、关闭码 1000 |
| 票据重放 | 被拒（HTTP 401） |

## 5. 固化发布脚本（3.5）

手工做了两遍之后，把动作固化成 `devops/scripts/agentforge-release`：

```
抢锁 → 校验 sha256 → 检查包内二进制 → 建版本目录 → 迁移
     → 原子切 current → 重启 → 健康门禁 → 失败回滚 → 清理旧版本
```

| 设计 | 原因 |
|---|---|
| env 按行解析，不 `source` | DSN 有括号，`source` 会语法错误 |
| 健康检查地址从 env 读 | 各机端口不同（18090 / 8090），脚本不用改 |
| 解析不出地址时退回 `systemctl is-active` | 不能"什么都没检查"却判通过 |
| 迁移失败不切流 | 线上保持原版本 |
| 只发后端时沿用上一版 `web/` | 否则切完站点 404 |
| sha256 自动读同目录 `.sha256` | 不需要人手抄哈希 |

用法：

```bash
sudo agentforge-release <版本> /tmp/agentforge_<版本>_linux_amd64.tar.gz --dry-run
sudo agentforge-release <版本> /tmp/agentforge_<版本>_linux_amd64.tar.gz
```

## 6. 编排平台（3.6）

安装、制品投递、审批门、通知的完整过程见 [step-03-pipewright.md](./step-03-pipewright.md)。

## 7. 这一步踩的坑

| 现象 | 原因 | 处理 |
|---|---|---|
| `tar: Cannot open: No such file or directory` | `tar -C` 不创建目标目录 | 先 `install -d` |
| `mv: cannot move ... No such file or directory` | `releases/` 目录不存在 | `mkdir -p` 或 `install -d` |
| `syntax error near unexpected token '('` | DSN 未加引号，`source` 时 bash 解析失败 | 值加双引号 |
| `DATABASE_DSN is required` | 上一条导致变量没赋值 | 同上 |
| ws 启动失败、端口被占 | 宿主机 8090 有别的程序 | 改 `WS_ADDR=127.0.0.1:18090` |
| `nginx: [emerg] open() ".../proxy_params" failed` | 宝塔 Nginx 无该文件 | 配置内联，不 `include` |
| `nginx: [emerg] open() "/var/log/nginx/..."` | 宝塔日志目录是 `/www/wwwlogs/` | 改用 `access_log off` 或换路径 |
| 首页没有 CSP / X-Frame-Options | `location` 内的 `add_header` 覆盖了 `server` 级的 | 安全头只在 `server` 级写 |
| `/readyz` 返回 200 和 HTML | 落进 SPA 兜底 | 显式 `return 404` |
| 静态资源只缓存 12 小时 | 面板的 `location ~* \.(js\|css)$` 抢在前面 | 用 `^~` 前缀 |
| `access_log off` 后没有 ws 访问日志 | 有意为之：票据在 query 里 | 依赖服务自身的结构化日志 |

## 8. 遗留

- 数据库的迁移账号与运行账号共用（都有 DDL），待拆分
- Nginx 配置里三处主机相关值（域名、ws 端口、root）目前手工替换，3.6 之后应由渲染产生
- certbot 会改写站点配置，未来从发布包覆盖配置时会丢掉 TLS 段，需要拆成独立文件
- 前端产物尚未打进发布包（`build.bat pack` 只含后端），靠 `--web` 参数单独传
