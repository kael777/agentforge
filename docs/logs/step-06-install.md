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
A：配置文件（计划） ──►  s3://agentforge-backup
B：MySQL 双库备份   ──►  （同一个仓库，按主机、标签、路径区分）
hub：监控数据卷      ──►  （同一个仓库，路径区分）
```

各主机按角色运行 timer，使用同一个仓库。prune 只在 hub 上运行，会锁仓库。计划与已启用状态见[服务清单](../services.md)。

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

## 5. MySQL 备份账号（需要备份的数据库主机）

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

从仓库根目录先预览角色和定时器列表，实际安装只在目标环境的变更窗口执行。

```bash
bash devops/scripts/agentforge-bootstrap.sh --role app --with-mysql --dry-run
bash devops/scripts/agentforge-bootstrap.sh --role hub --dry-run
```

模板服务和六个 timer 以 [devops/systemd](../../devops/systemd/) 中的文件为准。手工安装时保留各 timer 的 `Unit=agentforge-backup@<作业>.service`、缓存目录与关停超时设置。

脚本 `agentforge-backup.sh` 安装为 `/usr/local/sbin/agentforge-backup`，同时把 `backup_status.py` 装到同一目录。时效检查与手动取证均使用这个模块。策略格式、启动条件与检查命令见 [Step 8](./step-08-reliability.md#备份时效清单)。

已具备 Restic 和凭据的测试机也可单独安装脚本与 unit。以下命令从检出的版本复制文件，启用定时器另见第 7 节。

```bash
sudo install -m 755 devops/scripts/agentforge-backup.sh /usr/local/sbin/agentforge-backup
sudo install -m 644 devops/scripts/backup_status.py /usr/local/sbin/
sudo install -m 644 devops/systemd/agentforge-backup@.service devops/systemd/agentforge-backup-*.timer /etc/systemd/system/
sudo systemctl daemon-reload
```

## 7. 启用（按机器不同）

| 机器 | 启用 |
|---|---|
| **应用机** | `agentforge-backup-config.timer`，有 MySQL 任务时增加 `agentforge-backup-mysql.timer`。B 的两库备份已验收 |
| **hub** | `agentforge-backup-config.timer`、`agentforge-backup-volumes.timer`、`agentforge-backup-verify.timer`、`agentforge-backup-prune.timer`。有清单时可选 `agentforge-backup-freshness.timer` |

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
sudo /usr/local/sbin/agentforge-backup mysql      # 仅有 MySQL 备份任务的机器
sudo -E restic snapshots --compact
```

期望 `snapshots` 里能看到 `config` / `mysql` 两种 tag，`Host` 是各自主机名。

## 10. 关键测试：dump 失败不能被当成成功

运行 `python devops/scripts/restore-drill.py`。脚本在一次性实例中先导出不存在的库，要求返回非零，再正常导出，断言仓库最终恰好有一份 MySQL 快照。无需修改现有备份账号或系统配置。

## 11. 校验

```bash
sudo /usr/local/sbin/agentforge-backup verify
# 期望 "no errors were found"
```

## 12. 恢复演练（每月）

先跑[本地合成数据演练](./step-08-reliability.md#双版本恢复演练)，验证脚本、数据库和业务接口。真实备份恢复需要另外验收。

1. 在独立临时机器上准备与源库版本一致的空库。不要导入线上数据库或修改线上 API 的连接配置。
2. 从 `restic snapshots --json` 核对主机、mysql 标签、路径、时间和快照 ID。B 的记录是 MySQL 5.7 下的两个业务库，不能套用 AgentForge 示例库名。
3. 按选定快照 ID 导出对应 SQL，在隔离库导入。核对每个库的表清单、关键行数和业务抽样。若数据属于 AgentForge，再启动隔离 API 验证登录和业务读取。
4. 记录可恢复到的时间点、开始时间、业务验收时间、差异与清理结果。真实快照恢复通过后再追加验收台账。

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
