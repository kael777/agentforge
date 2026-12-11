# 凭据清单（本地维护，不入库）

> **本文件已在 `.gitignore` 中，只留在本机。**
> 只记录「有什么、在哪、谁能读、怎么换」，**不记录任何密码值**——值在密码管理器里。
>
> 用途：出事后照着这张表逐项重建，而不是靠回忆；轮换时知道改一处会波及哪里。

## 0. 快速统计

| 层 | 数量 | 存放 |
|---|---|---|
| 人用的（要能在手机上查） | 8 | 密码管理器 |
| 机器用的（服务进程读） | 7 | 服务器 600 文件 |
| 灾难恢复用 | 2 | 密码管理器 + 离线一份 |

## 1. 人用的（登录界面）

| # | 凭据 | 用途 | 位置 | 轮换影响 | 状态 |
|---|---|---|---|---|---|
| H1 | 宝塔面板账号 | 服务器面板 | 你记得 | 无业务影响 | 待改 |
| H2 | Grafana admin | 看板 | `infra/.env` + UI | 无 | 待改 |
| H3 | Uptime Kuma admin | 监控界面 | hub UI | 无 | 待改 |
| H4 | Pipewright 管理员 | 发布平台 | hub UI | 无 | 待改 |
| H5 | MySQL root | 应急操作 | `/root/.my.cnf` | 无（应用不用 root） | 待改 |
| H6 | 云服务商控制台 | 开机器、改安全组 | 你记得 | 无 | 建议开 MFA |
| H7 | 域名注册商 | DNS | 你记得 | 改 DNS 会断站 | **必须开 MFA** |
| H8 | GitHub 账号 | 代码 | 你记得 | CI/CD 全停 | **必须开 MFA** |

> H6/H7/H8 是最该先处理的三项：它们不是"密码泄漏"级别，而是"整个环境被接管"级别。

## 2. 机器用的（服务进程读）

| # | 凭据 | 用途 | 位置 | 权限 | 谁能读 | 轮换影响 |
|---|---|---|---|---|---|---|
| M1 | MySQL 应用账号密码 | api 连库 | `/etc/agentforge/api.env` | 640 root:agentforge | root、agentforge | 改库 → 同步改 env → 重启 api |
| M2 | JWT 签名密钥 | 签发 token | `api.env` | 同上 | 同上 | **所有人登录态失效**，需重新登录 |
| M3 | htpasswd（Loki/Prom 写入） | Alloy 推数据 | `infra/htpasswd` | 640 root:101 | root、容器内 uid 101 | 改后重启 authproxy + 重启 Alloy |
| M4 | Telegram bot token | 告警发送 | `/etc/agentforge/notify.conf` | 600 | root | BotFather `/revoke`，重启 Kuma/更新文件 |
| M5 | 探测账号密码 | Kuma 登录监控 | `/etc/agentforge/probe.env` | 600 | root | 改库 + 改文件，否则登录监控变红 |
| M6 | WireGuard 私钥 | 隧道 | `/etc/wireguard/private.key` | 600 | root | **每台机器各自一把**，换一把要同步改 hub 的 Peer 公钥 |
| M7 | SSH 私钥（ed25519） | 登录、发布 | 你本机；公钥在 `~deploy/.ssh/authorized_keys` | 你本机 | 你 | 换密钥要同时更新每台机器的 authorized_keys |

> M3 的属组 `101` 是因为容器里的 nginx worker 以 uid 101 运行——改成 600 会 500。

## 3. 灾难恢复用

| # | 凭据 | 用途 | 位置 | 备份方式 |
|---|---|---|---|---|
| R1 | Restic 仓库密码 | 解密备份 | 密码管理器 | **+ 离线一份（打印/纸条）** |
| R2 | age/SOPS 私钥（若启用） | 解密 git 里的密钥 | 密码管理器 | + 离线一份 |

**R 类的铁律**：不能只存在被备份的机器上。机器没了，密码跟着没了，备份等于 0。

## 4. 轮换顺序（按影响从小到大）

| 顺序 | 凭据 | 动作 | 验证 |
|---|---|---|---|
| 1 | H3 Kuma / H4 Pipewright / H2 Grafana | 界面里改 | 重新登录 |
| 2 | M4 Telegram token | BotFather `/revoke` → 更新 `notify.conf` → 重启 Kuma | 发测试消息 |
| 3 | M5 探测账号 | 改库密码 → 改 `probe.env` | 登录监控保持绿 |
| 4 | M1 MySQL 应用账号 | 改库 → 改 `api.env` → 重启 api | `curl /readyz` |
| 5 | M3 htpasswd | 重新生成 → 修属组/权限 → 重启 authproxy → 重启 Alloy | 带凭据测试返回非 401 |
| 6 | M2 JWT 密钥 | 改 `api.env` → 重启 api | **通知会被踢下线**，正常 |
| 7 | M6 WireGuard | 生成新密钥 → 更新 hub 的 Peer → 重启两端 | `wg show` 有握手 |
| 8 | M7 SSH 密钥 | 新公钥先加进 authorized_keys，验证后再删旧 | 新密钥能登录 |

**原则：先加新的、验证通过、再删旧的。** 尤其 6 和 7——直接替换会把自己锁在门外。

## 5. 灾难恢复的重建顺序

从零到业务可用，按依赖顺序：

```
1. 开机器、配安全组（H6）
2. 装依赖（Go 不需要，二进制自带；MySQL、Nginx）
3. 恢复 /etc/agentforge/*.env        ← 没有它服务起不来（M1、M2）
4. 恢复 MySQL 数据                    ← Restic（R1）
5. 恢复 /srv/agentforge（二进制）      ← 可直接重新下载，不必备份
6. 恢复 Nginx 站点配置                ← 宝塔会改，必须单独存
7. 起服务、验证 /healthz /readyz
8. 切 DNS（H7）
9. 恢复监控（Grafana/Kuma 数据）
```

第 3 步和第 4 步是**必须备份**的；第 5 步（二进制）可以不备份，重新发一次版即可。

## 6. 生成规范

```bash
# 32 位纯字母数字：190 bit 熵，且不破坏任何配置文件格式
openssl rand -base64 48 | tr -dc 'a-zA-Z0-9' | head -c 32; echo
```

**不要用** `P@ss#2027!` 这种：

| 字符 | 会坏在哪 |
|---|---|
| `$` | shell 展开 |
| `#` | 在 env 文件里可能被当注释 |
| `"` `'` | 破坏 JSON、破坏 curl 参数 |
| `@` | 一般没事，但 `user:pass@host` 里有歧义 |

已经踩过一次：探测账号密码里带 `@`，在 curl 和 env 里都要额外小心。

## 7. 维护约定

- 新增任何凭据 → **当天**加进这张表并存入密码管理器
- 本文件**只写位置，不写值**；即使误提交也不至于泄露
- 每 6 个月审视一次；疑似泄露立即轮换
- 离职/换设备时，属于"人用的"项全部轮换
