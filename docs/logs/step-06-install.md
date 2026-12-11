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
| restic | **≥ 0.17**（`--stdin-from-command` 需要）。⚠️ apt 源通常是 0.16.4，必须装官方二进制 |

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

1. R2 → **Create bucket** → 名字自定（本文示例用 `agentforge-backup`）
   ⚠️ **实际桶名必须与后面 `RESTIC_REPOSITORY` 里的完全一致**。
   名字不一致时 R2 返回的是 `Access Denied` 而不是 `NoSuchBucket`，
   看起来像权限问题，容易排查错方向。token 的「Specify bucket」也要选同一个桶。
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
# ⚠️ 不要用 apt 的 restic：Ubuntu 24.04 提供的是 0.16.4，
# 而备份脚本依赖 0.17+ 的 --stdin-from-command。
# apt install 会成功且不报警，但备份跑起来才失败（或更糟：用管道绕过，静默产生空快照）。
VER=$(curl -s https://api.github.com/repos/restic/restic/releases/latest \
      | grep -oP '"tag_name":\s*"v\K[^"]+')
cd /tmp
curl -fsSLO "https://github.com/restic/restic/releases/download/v${VER}/restic_${VER}_linux_amd64.bz2"
curl -fsSLO "https://github.com/restic/restic/releases/download/v${VER}/SHA256SUMS"
sha256sum -c SHA256SUMS --ignore-missing
bunzip2 -f "restic_${VER}_linux_amd64.bz2"
sudo install -m 755 "restic_${VER}_linux_amd64" /usr/local/bin/restic

# 删掉 apt 版本：两个 restic 共存时，"哪个生效"取决于 PATH 与 shell 缓存，
# 这种歧义比版本错误更难查。
sudo apt remove -y restic 2>/dev/null || true
hash -r

# 验证路径 + 版本 + 功能，三者都过才算装对
command -v restic && restic version
restic backup --help | grep -q stdin-from-command && echo "特性检查：通过" || echo "特性检查：失败"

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

> **推荐用 bootstrap，不要手抄。** unit 与脚本都在仓库里：
>
> | 文件 | 来源 |
> |---|---|
> | `agentforge-backup@.service` | `devops/systemd/` |
> | 四个 timer | `devops/systemd/` |
> | `agentforge-backup` | `devops/scripts/` |
>
> ```bash
> # 应用机
> sudo devops/scripts/agentforge-bootstrap.sh --role app --with-mysql
> # 基建机
> sudo devops/scripts/agentforge-bootstrap.sh --role hub
> # 先看它要做什么
> devops/scripts/agentforge-bootstrap.sh --role app --dry-run
> ```
>
> 它会：装固定版本 restic（sha256 校验）→ 建目录 → 装脚本与 unit → 按角色启用 timer
> → 自检 → 打印还需要人工填的凭据文件。**幂等**，可重复执行。
>
> 下面的手工步骤与之等价，留作理解原理或排查时参考。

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

> ⚠️ **不要在生产的同机上导入历史数据。** 导入会短暂锁表，且极易误连到生产实例。
> 演练应在本地或临时机器上做——把仓库密码和 S3 凭据带到那边即可。
> 另外：**恢复目标版本必须与源一致**。MySQL 8.0 的 dump 不能反向导入 5.7。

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
| `restic version` 仍是 0.16.x | 装了新版但 PATH/缓存指向 apt 版 | `sudo apt remove -y restic`、`hash -r`、`command -v restic` 三连 |
| systemd 下 `unable to locate cache directory` | 系统服务不设 `HOME`，restic 找不到缓存目录 | unit 里加 `CacheDirectory=restic` + `Environment=RESTIC_CACHE_DIR=/var/cache/restic` |
| `enable --now` 成功但 timer 起不来 | 定时器默认找同名 service，而实际是模板 `@.service` | timer 里加 `Unit=agentforge-backup@mysql.service` |
| `Stat(<config/>) failed: Access Denied` | 桶名不一致或 token 范围不含该桶。R2 不返回 NoSuchBucket，所以看着像权限问题 | 核对 `RESTIC_REPOSITORY` 路径与 token 的桶范围 |
| dump 报 `PROCESS privilege(s)` | MySQL 8.0+ 默认导出表空间信息 | 加 `--no-tablespaces` |
| dump 报 `unknown variable 'set-gtid-purged'` | 客户端是 MariaDB，不认 MySQL 专有选项 | 不传该参数；确实需要时设 `GTID_PURGED_OFF=1` |
| 备份"成功"但快照是空的 | 没用 `--stdin-from-command`，管道掩盖了 mysqldump 失败 | 升级到 restic ≥ 0.17 并改回该参数 |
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
