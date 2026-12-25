# Step 6：备份与恢复（实施记录）

> 日期：2026-12-11 ｜ 环境：hub + A + B（实验库） ｜ 当时状态：**备份链路已通，恢复演练待本地执行**
>
> 2026-12-25 更新见 [Step 8](./step-08-reliability.md)。合成数据的本地双版本演练已通过，真实快照恢复仍待验收。
> 可直接执行的步骤见 `step-06-install.md`。

## 0. 这一节的唯一标准

**备份的价值等于最近一次恢复成功的价值。**

所以本文第 5 节要明确区分：哪些是「已验证」，哪些只是「跑过一次任务」。定时任务返回 0 不等于能恢复。

## 1. 做了什么

```
B（有业务库）  ──┐
A（配置）      ──┼──► R2 桶 backup ──► restic 仓库
hub（监控数据）──┘
```

| 作业 | 跑在哪 | 频率 | 内容 |
|---|---|---|---|
| `config` | A、hub | 每天 03:10 | `/etc/agentforge`、`/etc/alloy`、systemd unit、`/etc/restic/env` |
| `mysql` | B（后续 A） | 每天 03:20 | `clinic` + `mistake_book` 两个库 |
| `volumes` | hub | 每周日 03:30 | Grafana / Kuma 的 SQLite 卷 |
| `verify` | hub | 每周日 05:00 | `check --read-data-subset=10%` |
| `prune` | hub | 每周日 05:30 | 按 tag 删旧（串行，会锁仓库） |

一个脚本五个作业（`agentforge-backup <job>`），共享同一套凭据、通知与错误处理。

## 2. 三个关键设计

### 2.1 `--stdin-from-command`

```bash
restic backup --stdin ... --stdin-from-command -- mysqldump ...
```

普通管道 `mysqldump | restic backup --stdin` 在 mysqldump 失败时，会生成一个
**"成功但内容为空"的快照**——比没有备份更危险，因为监控显示绿。

这次实际验到了它的作用：`--set-gtid-purged` 参数不被 MariaDB 客户端接受，
mysqldump 退出码 7，restic 立刻报 `command failed: exit status 7`，**没有产生快照**。

### 2.2 卷备份先停容器

Grafana 与 Kuma 用 SQLite。运行中 `tar` 可能拷到写了一半的库，
恢复时才发现损坏。每周停几秒换"一定能用"，划算。

### 2.3 只有失败才通知

每天成功不打扰人。更重要的原因：**"备份成功"的高频消息会把真正的告警淹没**。

## 3. 备份账号的最小权限

```sql
GRANT SELECT, LOCK TABLES, SHOW VIEW, EVENT, TRIGGER ON <db>.* TO 'backup'@'localhost';
```

只给这五项。给 `ALL` 的话，备份账号泄露 = 数据库被接管。

## 4. 踩的坑

| # | 现象 | 原因 | 处理 |
|---|---|---|---|
| 4.1 | `Stat(<config/>) failed: Access Denied` | 桶名不一致：文档示例写 `agentforge-backup`，实际建的是 `backup`。R2 对无权限资源一律返回 Access Denied，**不报 NoSuchBucket**，看起来像权限问题 | 改 `RESTIC_REPOSITORY` 的路径 |
| 4.2 | 同上（改桶名后仍报） | token 的「Specify bucket」指向不存在的桶 | 重建 token 或改桶范围 |
| 4.3 | `--set-gtid-purged` 报 `unknown variable` | 服务端 MySQL 5.7，但客户端是 MariaDB 10.11 的 mysqldump，不认 MySQL 专有选项 | 改成可选：`GTID_PURGED_OFF=1` 时才加 |
| 4.4 | `PROCESS privilege(s) for this operation` when dumping tablespaces | MySQL 8.0+ 默认导出表空间信息，需要 PROCESS 权限 | 加 `--no-tablespaces`（逻辑恢复不需要它，比加权限更对） |
| 4.5 | systemd 下 `unable to locate cache directory: neither $XDG_CACHE_HOME nor $HOME are defined` | **systemd 的系统服务不设 HOME**；手工 shell 有 `HOME=/root` | unit 里 `CacheDirectory=restic` + `Environment=RESTIC_CACHE_DIR`；脚本里也兜底（cron 同样缺 HOME） |
| 4.6 | `enable --now` 建了软链但 timer 起不来 | 定时器默认找同名 service，而实际是模板 `agentforge-backup@.service` | timer 里显式 `Unit=agentforge-backup@mysql.service` |
| 4.7 | `restic version` 仍是 0.16.4 | apt 源是 0.16，装到 `/usr/local/bin` 后 PATH/缓存仍指向 `/usr/bin` | 删掉 apt 版 + `hash -r`，并做功能检查而非只看版本号 |
| 4.8 | `/etc/restic/mysql.cnf: No such file or directory` | 目录未创建（步骤被跳过） | `sudo install -d -m 700 /etc/restic` |

四条里最值得记的是 4.5 和 4.1：

- **4.5 是"手工能跑、服务跑不了"的典型**——差异全在环境变量。用
  `env -i PATH=... script` 可以提前复现。
- **4.1 是"报错信息指向错误的方向"**——Access Denied 同时掩盖"桶不存在"，
  盯着权限查会白费时间。

## 5. 验证状态

| 项 | 状态 | 证据 |
|---|---|---|
| 仓库初始化，两个客户端都能连 | ✅ | hub 与 B 的 `restic snapshots` 都显示同一仓库 ID `36e1f971` |
| 多库 dump 成功 | ✅ | `clinic mistake_book` 28.1 MiB 原始 → 3.84 MiB 存储 |
| 快照生成 | ✅ | `restic snapshots` 2 条（手工一次 + 服务一次） |
| dump 失败不会静默成功 | ✅ | 参数错误时退出码 7、无新快照 |
| systemd 定时器能触发 | ✅ | `systemctl start agentforge-backup@mysql.service` 成功 |
| **恢复演练** | ⏳ **待执行** | 生产机导入历史数据有风险，改在本地隔离环境做 |
| 每周 `verify` / `prune` 排程 | ⏳ hub 上尚未启用 |
| A 的 `config` 作业 | ⏳ 尚未启用 |

**没有第 6 行的 ✅，前五行都只是"备份任务在跑"，不是"备份可用"。**

## 6. 恢复演练的正确做法

**不要在生产库所在机器上恢复历史数据**——`mysql` 客户端导入会短暂锁表，
而且极易误连到生产实例。

正确做法：本地或临时机器上起一个隔离的 MySQL（**版本必须是 5.7**，
8.0 的 dump 不能反向导入 5.7）：

```bash
docker run -d --name restore-test -e MYSQL_ROOT_PASSWORD=test -p 13307:3306 mysql:5.7
```

恢复步骤见 `step-06-install.md` 第 12 节。通过标准四条：

1. 导入无错误
2. 两个库都在
3. 表数量与生产一致
4. 抽查表的行数一致

## 7. 遗留

- **恢复演练未完成**：Step 6 的核心验收项，本地执行后补台账
- **`verify` 与 `prune` 未排程**：hub 上还没启用这两个 timer，仓库还没被校验过
- **A 未接入 `config` 作业**：A 上的 `/etc/agentforge` 与 Nginx 配置目前没备份
- **Nginx 配置未纳入**：宝塔会改写站点配置，`/www/server/panel/vhost/nginx` 需要单独加进 `config` 作业的路径
- **MySQL 5.7 已 EOL**（2023-10 停止支持）：不影响备份，但升级路径要单独规划
- **仓库密码的离线副本**：需要确认已经打印/离线保存，否则机器全挂等于备份作废
- **没有监控"备份是否发生"**：现在只在失败时通知。若 timer 被停用或机器关机，
  不会有任何告警——连续 7 天没有新快照这件事，目前没人知道

最后一条值得单独强调：**"备份失败"有告警，"备份根本没跑"没有**。这两种状态在监控上
看起来一样——都是"没有新快照"，但后者更常见（改配置时禁用了 timer、机器重装）。
