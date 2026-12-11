# Step 6 安装手册：Restic 备份与恢复演练

> 目标：每天自动备份，每周校验，**每月能真的恢复出来并跑通业务**。
>
> 唯一标准：**备份的价值等于最近一次恢复成功的价值。**
> 定时任务跑成功不算验收，"从备份恢复出来、登录成功"才算。

## 0. 前置

| 项 | 要求 |
|---|---|
| 对象存储桶 | S3 兼容（R2 / B2 / OSS / MinIO），**私有** |
| API 凭据 | 只授权该桶的 Object Read & Write |
| restic 密码 | 32 位随机，存密码管理器 **+ 离线一份** |
| restic | ≥ 0.17（`--stdin-from-command` 需要） |

```
备份源                    仓库                  
A：MySQL、/etc/...   ──►  s3://agentforge-backup
hub：监控数据卷      ──►  （同一个仓库，路径区分）
```

**两台各跑各的 timer，同一个仓库。** prune 只在 hub 上跑（会锁仓库）。

---

# 第一部分：初始化（hub 上做一次）

## 1. 开桶

Cloudflare R2 为例：

1. R2 → **Create bucket** → `agentforge-backup`
2. 桶设置开 **Object Versioning**（防误删、防被勒索后连历史一起没）
3. **Manage R2 API Tokens** → Create token
   - 权限：**Object Read & Write**
   - 范围：**只限这个桶**
4. 记下 `Access Key ID`、`Secret Access Key`、`Endpoint`

## 2. 生成仓库密码

```bash
openssl rand -base64 32
```

**立刻存三处**：

| 位置 | 用途 |
|---|---|
| 密码管理器（AgentForge / R1） | 日常 |
| **离线（打印纸 / U 盘）** | 机器全挂时唯一能救你的 |
| 服务器 `/etc/restic/password` | 自动化要读 |

⚠️ 只有第三份 = 备份等于没有。

## 3. 配 restic

```bash
sudo apt install -y restic
restic version          # 确认 ≥ 0.17

sudo install -d -m 700 /etc/restic

sudo tee /etc/restic/env >/dev/null <<'EOF'
export RESTIC_REPOSITORY="s3:https://<account-id>.r2.cloudflarestorage.com/agentforge-backup"
export RESTIC_PASSWORD_FILE=/etc/restic/password
export AWS_ACCESS_KEY_ID="<Access Key ID>"
export AWS_SECRET_ACCESS_KEY="<Secret Access Key>"
export AWS_DEFAULT_REGION="auto"
EOF
sudo chmod 600 /etc/restic/env

sudo tee /etc/restic/password >/dev/null <<'EOF'
<第 2 步生成的 32 位密码>
EOF
sudo chmod 600 /etc/restic/password

source /etc/restic/env
sudo -E restic init
```

期望：`created restic repository ... at s3:...`

## 4. 立刻验证

```bash
source /etc/restic/env
sudo -E restic snapshots     # 期望 "no snapshots found"
sudo -E restic check         # 期望 "no errors were found"
```

**两条都过再往下。** init 成功但 check 失败的情况存在（权限只给了写没给删）。

---

# 第二部分：备份账号与脚本

## 5. MySQL 备份账号（A 上）

```sql
CREATE USER 'backup'@'localhost' IDENTIFIED BY '<32 位随机>';
GRANT SELECT, LOCK TABLES, SHOW VIEW, EVENT, TRIGGER ON agentforge.* TO 'backup'@'localhost';
FLUSH PRIVILEGES;
```

凭据放文件，不进命令行（`ps` 能看到）：

```bash
sudo tee /etc/restic/mysql.cnf >/dev/null <<'EOF'
[client]
user=backup
password=<同一个密码>
host=localhost
EOF
sudo chmod 600 /etc/restic/mysql.cnf
```

## 6. 安装脚本与 unit

```powershell
# Windows
scp devops\scripts\agentforge-backup.sh root@<目标机>:/tmp/
```

```bash
sudo install -m 755 /tmp/agentforge-backup.sh /usr/local/sbin/agentforge-backup
sudo install -d -m 755 /var/lib/agentforge-backup
```

模板 unit（一台机器一份，按作业实例化）：

```bash
sudo tee /etc/systemd/system/agentforge-backup@.service >/dev/null <<'EOF'
[Unit]
Description=AgentForge backup (%i)
After=network-online.target docker.service
Wants=network-online.target

[Service]
Type=oneshot
ExecStart=/usr/local/sbin/agentforge-backup %i
Nice=10
IOSchedulingClass=best-effort
IOSchedulingPriority=7
EOF
```

四个 timer：

```bash
sudo tee /etc/systemd/system/agentforge-backup-config.timer >/dev/null <<'EOF'
[Unit]
Description=Backup config (daily)

[Timer]
OnCalendar=*-*-* 03:10:00
Persistent=true
RandomizedDelaySec=300

[Install]
WantedBy=timers.target
EOF

sudo tee /etc/systemd/system/agentforge-backup-mysql.timer >/dev/null <<'EOF'
[Unit]
Description=Backup MySQL (daily)

[Timer]
OnCalendar=*-*-* 03:20:00
Persistent=true
RandomizedDelaySec=300

[Install]
WantedBy=timers.target
EOF

sudo tee /etc/systemd/system/agentforge-backup-volumes.timer >/dev/null <<'EOF'
[Unit]
Description=Backup monitoring volumes (weekly)

[Timer]
OnCalendar=Sun 03:30:00
Persistent=true

[Install]
WantedBy=timers.target
EOF

sudo tee /etc/systemd/system/agentforge-backup-verify.timer >/dev/null <<'EOF'
[Unit]
Description=Verify repository (weekly)

[Timer]
OnCalendar=Sun 05:00:00
Persistent=true

[Install]
WantedBy=timers.target
EOF

sudo tee /etc/systemd/system/agentforge-backup-prune.timer >/dev/null <<'EOF'
[Unit]
Description=Forget old snapshots (weekly, must run alone)

[Timer]
OnCalendar=Sun 05:30:00
Persistent=true

[Install]
WantedBy=timers.target
EOF

sudo systemctl daemon-reload
```

> `RandomizedDelaySec` 让两台机器的备份错开，避免同时打存储。

## 7. 启用（按机器不同）

| 机器 | 启用 |
|---|---|
| **A** | `agentforge-backup-config.timer`、`agentforge-backup-mysql.timer` |
| **hub** | `agentforge-backup-config.timer`、`agentforge-backup-volumes.timer`、`agentforge-backup-verify.timer`、`agentforge-backup-prune.timer` |

```bash
sudo systemctl enable --now agentforge-backup-config.timer
# ……按上表逐个启用
systemctl list-timers | grep agentforge
```

## 8. 路径按机器覆盖

`config` 作业的默认路径偏应用机。hub 上覆盖：

```bash
sudo tee /etc/restic/paths.conf >/dev/null <<'EOF'
PATHS=(
  /opt/agentforge-src/devops/docker/infra
  /opt/agentforge-src/devops/uptime-kuma
  /opt/agentforge-src/devops/alloy
  /etc/alloy
  /etc/restic/env
)
EOF
sudo chmod 600 /etc/restic/paths.conf
```

---

# 第三部分：验收

## 9. 手工跑一遍（每台）

```bash
sudo /usr/local/sbin/agentforge-backup config
sudo /usr/local/sbin/agentforge-backup mysql      # 仅 A
sudo -E restic snapshots --compact
```

期望 `snapshots` 里能看到 `config` / `mysql` 两种 tag，`Host` 是各自主机名。

## 10. 关键测试：dump 失败不能被当成成功

```bash
# 临时把 mysql.cnf 的密码改错
sudo sed -i 's/^password=.*/password=wrong/' /etc/restic/mysql.cnf
sudo /usr/local/sbin/agentforge-backup mysql; echo "exit=$?"
```

期望：**非 0 退出 + 收到一条失败通知 + 快照数量没有增加**。

```bash
sudo -E restic snapshots --tag mysql | tail -3
```

改回来：

```bash
sudo sed -i 's/^password=.*/password=<原密码>/' /etc/restic/mysql.cnf
```

> 这条测试的是 `--stdin-from-command`。用普通管道的话，mysqldump 失败会
> 生成一个"成功但内容为空"的快照——比没有备份更危险。

## 11. 校验

```bash
sudo /usr/local/sbin/agentforge-backup verify
# 期望 "no errors were found"
```

## 12. 恢复演练（每月，最重要）

```bash
# 1. 起一个空 MySQL（版本要与生产一致）
docker run -d --name restore-test -e MYSQL_ROOT_PASSWORD=test \
  -p 127.0.0.1:13307:3306 mysql:8.0

sleep 30

# 2. 取最新快照
sudo -E restic restore latest --target /tmp/restore-test --tag mysql
ls -R /tmp/restore-test | head

# 3. 找到 dump 并导入
DUMP=$(sudo find /tmp/restore-test -name '*.sql' | head -1)
mysql -h 127.0.0.1 -P 13307 -uroot -ptest < "$DUMP"

# 4. 验证 schema 与数据
mysql -h 127.0.0.1 -P 13307 -uroot -ptest -e 'SHOW TABLES' agentforge
mysql -h 127.0.0.1 -P 13307 -uroot -ptest -e 'SELECT COUNT(*) FROM users' agentforge
```

**5. 业务级验证（这一步才叫演练通过）**

临时把 API 指到 13307：

```bash
sudo systemctl edit agentforge-api --force --full
# 或在 /etc/agentforge/api.env 里临时改 DATABASE_DSN
```

重启后：

```bash
curl -s -X POST http://127.0.0.1:55555/api/v1/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"email":"probe@agentforge.local","password":"<探测账号密码>"}'
```

**能拿到 token = 恢复真的可用。** 然后改回来、重启、清理：

```bash
docker rm -f restore-test
sudo rm -rf /tmp/restore-test
```

记下整个演练的耗时——那是真实的 RTO。

---

# 第四部分：故障速查

| 现象 | 原因 |
|---|---|
| `repository is already locked` | 两个 prune 并发；`restic unlock` 后改成串行 |
| `restic backup` 报 "command failed" | `--stdin-from-command` 捕获到 mysqldump 的真实错误，查 dump 输出 |
| 快照没增加 | timer 没跑（`systemctl list-timers`）；或 env 权限不对（restic 读不到） |
| 恢复后中文乱码 | dump 少了 `--default-character-set=utf8mb4` |
| `check` 很慢 | 正常，`--read-data-subset` 调小或接受它慢——每月一次的成本 |
| 备份成功但通知没发 | `notify.conf` 缺失或 token 过期；失败才通知，成功本来就不发 |

---

# 附：保留策略

| tag | 频率 | 保留 |
|---|---|---|
| `config` | 每天 | 14 天 + 8 周 + 6 月 |
| `mysql` | 每天 | 7 天 + 4 周 + 3 月 |
| `volumes` | 每周 | 8 周 + 6 月 |

`--keep-daily N` 是"保留 N 个不同日期各一份"，不是"N 次运行"。

**为什么数据库也每天**：restic 去重让增量几乎免费，而 3 天一次的 RPO（最多丢 72 小时用户数据）对业务来说太长。

**为什么 Grafana/Kuma 每周**：丢了重配即可，不影响用户。
