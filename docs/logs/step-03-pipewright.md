# Step 3：Pipewright 部署编排

> 日期：2026-12-11 ｜ 环境：单台 Ubuntu 测试机（自环形态）｜ 状态：完成

## 0. 摘要

这次不接生产，而是让 Pipewright 和它的部署目标跑在同一台机器上，把"编排体系"完整走一遍：

```
源码拉取 → 容器内脚本 → 制品登记 → SSH 投递 → 目标机执行 → 软链切换
                                        └ 审批门 ← 人工批准
                                        └ 通知
```

四段链路 + 审批门 + 通知全部实测通过。自环形态的限制：**部署工具与被部署目标同机，
工具故障时无法自救**，因此只能用于演练。

## 1. 安装

### 1.1 一键脚本（第一次：只装了二进制）

```bash
curl -fsSL https://raw.githubusercontent.com/huangchengsir/pipewright/master/install.sh | sh
```

```
==> 查询最新版本…
==> 安装 pipewright v2.5.0(linux/amd64) · github
==> 下载 pipewright_2.5.0_linux_amd64.tar.gz…
==> 核验校验和…
==> 解包…
==> 安装到 /usr/local/bin…
==> 完成 ✓  pipewright 2.5.0 (commit e327187, linux/amd64)
提示: 未检测到 Docker。平台可运行,但「隔离构建 / 容器部署」需要它
提示: 如需开机自启 + 自更新,重跑时加 SETUP_SERVICE=1(装为 systemd 服务)。
```

`ss -tlnp | grep 8080` 无输出——**只有二进制，没有服务**。

### 1.2 第二次：加 `SETUP_SERVICE=1`

```bash
sudo SETUP_SERVICE=1 \
  sh -c "$(curl -fsSL https://raw.githubusercontent.com/huangchengsir/pipewright/master/install.sh)"
```

这次建账号、生成 `master.key`、写 `/etc/pipewright/pipewright.env`、装 systemd。

| 路径 | 内容 |
|---|---|
| `/usr/local/bin/pipewright` | 二进制 |
| `/var/lib/pipewright` | 数据（SQLite）与工作目录 |
| `/etc/pipewright/master.key` | 凭据库加密密钥 |
| `/etc/pipewright/pipewright.env` | 运行配置 |

> 脚本**不持久化** `PIPEWRIGHT_ADMIN_PASSWORD`。官方文档里的
> `PIPEWRIGHT_ADMIN_PASSWORD=change-me pipewright` 是**前台直接跑二进制**的用法，
> `SETUP_SERVICE=1` 这条路径不会把它写进 env。密码在 1.3 手工补。

### 1.3 改监听地址与管理员密码

```bash
ss -tlnp | grep 8080
# LISTEN 0 4096 *:8080            ← 默认绑所有网卡

sudo grep -E 'ADDR|ADMIN' /etc/pipewright/pipewright.env
# PIPEWRIGHT_ADDR=:8080           ← 没有 ADMIN 行
```

```bash
sudo sed -i 's|^PIPEWRIGHT_ADDR=.*|PIPEWRIGHT_ADDR=127.0.0.1:8080|' /etc/pipewright/pipewright.env

if sudo grep -q '^PIPEWRIGHT_ADMIN_PASSWORD=' /etc/pipewright/pipewright.env; then
  sudo sed -i 's|^PIPEWRIGHT_ADMIN_PASSWORD=.*|PIPEWRIGHT_ADMIN_PASSWORD="<强密码>"|' /etc/pipewright/pipewright.env
else
  echo 'PIPEWRIGHT_ADMIN_PASSWORD="<强密码>"' | sudo tee -a /etc/pipewright/pipewright.env
fi

sudo chmod 640 /etc/pipewright/pipewright.env
sudo systemctl restart pipewright
```

管理员账号只在"没有管理员时"创建。第一次启动密码没配上，所以没建；补上再重启才创建。

### 1.4 切到专用用户

安装脚本默认以 root 运行服务。这个平台持有能登录目标机的私钥，不应以 root 运行。

```bash
sudo adduser --system --home /var/lib/pipewright --shell /usr/sbin/nologin pipewright
sudo addgroup --system pipewright          # --system 不会建同名组
sudo usermod -g pipewright pipewright

sudo chown -R pipewright:pipewright /var/lib/pipewright
sudo chown pipewright:pipewright /etc/pipewright/master.key
sudo chmod 400 /etc/pipewright/master.key
sudo chown root:pipewright /etc/pipewright/pipewright.env
sudo chmod 640 /etc/pipewright/pipewright.env

sudo systemctl edit pipewright        # 写入 [Service] User=/Group=
sudo systemctl daemon-reload && sudo systemctl restart pipewright
systemctl show pipewright -p User -p Group
```

`master.key` 必须是**属主可读**（400 且属主为服务用户）。如果写成 `root:pipewright 400`，
组权限是空集，服务读不到，界面会提示「保险库未配置 master key」。

### 1.5 验收

```bash
ss -tlnp | grep 8080
# LISTEN 0 4096 127.0.0.1:8080

sudo journalctl -u pipewright -n 20 --no-pager | grep -E 'auth|vault|listening'
# [vault] Master key loaded; credential vault is available
# pipewright listening on 127.0.0.1:8080
```

## 2. 访问

只绑回环，用 SSH 隧道：

```powershell
# 开发机（PowerShell）
ssh -i $HOME\.ssh\agentforge_key -N -L 8080:127.0.0.1:8080 root@<主机>
```

窗口停住不动是正常的（`-N` 只转发）。验证：

```powershell
Test-NetConnection 127.0.0.1 -Port 8080 | Select-Object TcpTestSucceeded    # True
Test-NetConnection <主机公网IP> -Port 8080 | Select-Object TcpTestSucceeded  # False
```

浏览器 `http://127.0.0.1:8080`。

## 3. 准备部署目标

### 3.1 可登录的部署用户

```bash
sudo adduser --disabled-password --gecos "" deploy
sudo install -d -m 700 -o deploy -g deploy /home/deploy/.ssh
sudo usermod -aG sudo deploy
```

### 3.2 部署专用密钥

```bash
sudo -u pipewright mkdir -p /var/lib/pipewright/.ssh && sudo chmod 700 /var/lib/pipewright/.ssh
sudo -u pipewright ssh-keygen -t ed25519 -C "pipewright@test" -N "" -f /var/lib/pipewright/.ssh/id_ed25519
sudo cat /var/lib/pipewright/.ssh/id_ed25519.pub

cat <<'PUB' | sudo tee -a /home/deploy/.ssh/authorized_keys
<上一步打印的公钥>
PUB
sudo chown deploy:deploy /home/deploy/.ssh/authorized_keys && sudo chmod 600 /home/deploy/.ssh/authorized_keys
```

### 3.3 known_hosts

平台拒绝未知主机密钥，必须先写入并核对指纹。

```bash
sudo -u pipewright ssh-keyscan -H 127.0.0.1 >> /var/lib/pipewright/.ssh/known_hosts
sudo chmod 600 /var/lib/pipewright/.ssh/known_hosts

sudo ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub
sudo -u pipewright ssh-keygen -lf /var/lib/pipewright/.ssh/known_hosts
# 两行 ED25519 指纹必须一致
```

### 3.4 验证

```bash
sudo -u pipewright ssh -i /var/lib/pipewright/.ssh/id_ed25519 deploy@127.0.0.1 'echo CONNECT-OK'
```

### 3.5 预建部署目录

`deploy_ssh` 只会 `mkdir -p` 目标路径的最后几层，**不会创建父目录**。

```bash
sudo install -d -o deploy -g deploy -m 755 /opt/app
```

## 4. 平台配置

### 4.1 凭据保险库

设置 → 安全与账户 → 凭据保险库 → 添加凭据：

| 字段 | 值 |
|---|---|
| 名称 | `test-local-deploy` |
| 类型 | SSH 私钥 |
| 密钥内容 | `sudo cat /var/lib/pipewright/.ssh/id_ed25519` 的完整内容（含 BEGIN/END） |

保存后列表显示掩码，审计日志留一条记录。

### 4.2 服务器

设置 → 资源与发布 → 服务器 → 登记服务器：

| 字段 | 值 |
|---|---|
| 名称 | `test-local` |
| 主机 | `127.0.0.1` |
| 端口 | `22` |
| 用户 | `deploy` |
| 凭据 | `test-local-deploy` |

「测试连接」返回内核版本即通。

> 这一步验证的是**平台发起的 SSH**，和 3.4 的命令行验证是两条独立路径，两条都通才算对齐。

### 4.3 项目

项目 → 新建项目。这个版本**强制绑定 Git 仓库**：

| 字段 | 值 |
|---|---|
| 名称 | `test-drill` |
| 仓库地址 | `https://github.com/<owner>/<repo>.git` |
| 仓库凭据 | GitHub fine-grained token（Contents: Read-only，只选该仓库） |
| 默认分支 | `main` |

### 4.4 流水线

画布结构：`流水线源码 → 阶段 1 构建 → 阶段 2 部署`

**阶段 1（构建）** 放两个串行节点：

| 节点 | 类型 | 配置 |
|---|---|---|
| `drill-script` | 自定义脚本 | 镜像 `alpine:3.20`；命令见下；产物 `drill.txt` |
| `deploy-drill` | SSH 部署 | 服务器 `test-local`；路径 `/opt/app`；命令见下 |

```
# drill-script
hostname
uname -m
echo "drill-$(date -u +%H%M%S)" > drill.txt
cat drill.txt
```

```
# deploy-drill 的重启/切换命令（一行一条，没有连接符）
hostname
id
pwd
ls -l
cat drill.txt
```

**阶段 2（部署）**：勾选「进入本阶段前需人工审批」，加一个 `deploy_ssh` 节点（`post-approval`），
命令为 `cat drill.txt` 与 `date` 两行。

### 4.5 通知

设置 → 通知 → 新增渠道，类型选**飞书（自定义机器人）**。通用 Webhook 需要自己拼 JSON 与签名，
飞书类型由平台处理。

| 字段 | 值 |
|---|---|
| 渠道名称 | `ops-feishu` |
| Webhook 地址 | 飞书群 → 群机器人 → 自定义机器人 的地址 |

然后在流水线末尾加 `notify` 节点引用该渠道。

## 5. 实战运行

### 5.1 第一次：`artifact not found`

```
SSH 部署本次产物到服务器 <id>（策略 rolling(默认)）…
部署失败: deploy: no target operation dispatched
deploy: artifact not found for run
```

`deploy_ssh` 是**制品投递**模型：先传产物、再切软链、最后执行重启命令。没有产物就在派发阶段失败，
根本没走到 SSH。同一次运行里源码节点成功，说明 **git 拉取不需要 Docker**。

### 5.2 第二次：补上产物节点，仍 0 秒失败

换成「自定义脚本」节点（它有「产物路径」一栏，可声明制品）后，仍失败：

```
drill-script  失败  0s
（日志：该运行没有日志记录）
```

原因是 `pipewright` 用户不在 `docker` 组，容器起不来。

```bash
sudo usermod -aG docker pipewright
sudo systemctl restart pipewright
```

之后成功：

```
$ docker run --name pw-task-... -v .../workspace -w /workspace ... alpine:3.20
3.20: Pulling from library/alpine
制品库: 已归档 jar drill.txt
已产出产物: test-drill-drill.txt (archive, drill.txt)
```

### 5.3 第三次：部署报 Permission denied

```
mkdir: cannot create directory '/opt/app': Permission denied
test-local: failed — 部署命令退出码 1
```

部署以 `deploy` 用户执行，`/opt` 属于 root。按 3.5 预建目录后通过。

### 5.4 第四次：全流程成功

```
→ SSH 部署本次产物到服务器 <id>（策略 rolling）
readlink /opt/app/current          （首次不存在，退出码 1，被容忍）
mkdir -p /opt/app/releases/<runId>
Upload verified 13/13 bytes
ln -sfn /opt/app/releases/<runId> /opt/app/current.tmp
mv -T /opt/app/current.tmp /opt/app/current
cd "/opt/app/current" && set -e
  hostname → <host>
  id       → uid=1002(deploy)
  pwd      → /opt/app/current
  ls -l    → drill.txt 13 bytes
  cat      → drill-033510
test-local:success — 零停机部署完成
```

### 5.5 第五次：审批门与回滚

给「部署」阶段勾上审批后：

```
⏸ 阶段「部署」等待人工审批...
✅ 审批通过,继续执行
```

阶段卡片出现「门控」标记，不批准流程不继续。

同一次运行里把命令误写成 `cat drill.txt + date`（用 `+` 当分隔符），逐行执行时
`+` 和 `date` 都被当成文件名，`cat` 退出码 1。日志末尾：

```
ln -sfn /opt/app/releases/<上一个> /opt/app/current.tmp
mv -T /opt/app/current.tmp /opt/app/current
```

命令失败后自动把 `current` 指回上一个版本——一次免费的回滚验证。

改成两条独立命令后，三阶段全绿，总耗时 7s。

## 6. 踩的坑汇总

| 现象 | 原因 | 处理 |
|---|---|---|
| 装完没有服务 | 脚本默认只装二进制 | 加 `SETUP_SERVICE=1` |
| 登录报"没有管理员" | 密码只在**首次初始化**时生效，且脚本不持久化该变量 | 手工写进 env 后重启 |
| `ss` 显示 `*:8080` | `PIPEWRIGHT_ADDR` 默认绑所有网卡 | 改为 `127.0.0.1:8080` |
| Docker 提示被当成必需 | 提示不等于必需 | 只有 `script` 任务和隔离构建需要；SSH 部署与通知不需要 |
| `chown: invalid group` | `adduser --system` 默认进 `nogroup`，不建同名组 | `addgroup --system` + `usermod -g` |
| 界面提示"保险库未配置 master key" | 切服务用户后，`root:pipewright 400` 的组权限是空集 | 属主改为服务用户，`400` |
| `script` 节点 0 秒失败且无日志 | 服务用户不在 `docker` 组，容器起不来 | `usermod -aG docker` 后重启 |
| `mkdir: Permission denied` | 部署路径父目录不存在且部署用户无权限 | `install -d -o deploy /opt/app` |
| `cat: +: No such file` | 两条命令写在一行，用 `+` 连接 | 一行一条 |
| 隧道报 `bind: Address already in use` | 本机残留 Pipewright 进程 | 先停本机进程 |
| 在服务器上执行隧道命令 | 隧道必须在客户端执行 | 回开发机跑 |

### 6.1 自查脚本

上面这些坑有一个共同点：**都不是配置写错，而是环境少了一步**，表现是静默失败
（服务在跑但读不到密钥、节点 0 秒失败无日志、部署报权限错误）。

靠文档一步步做，漏一条就得回来翻。所以配了一个自查脚本 `devops/scripts/pipewright-precheck.sh`：

```bash
sudo bash devops/scripts/pipewright-precheck.sh
sudo bash devops/scripts/pipewright-precheck.sh --target deploy@10.88.0.11
```

它逐条检查并给出 PASS / FAIL / WARN：

| 组 | 检查项 |
|---|---|
| 安装与服务 | 二进制、服务运行中、运行用户不是 root、只监听回环 |
| 密钥与配置 | master.key 属主与权限、**服务用户能否真的读到**、ADDR 是否回环、管理员密码 |
| Docker | 服务用户能否访问 Docker（script 节点的前提） |
| 部署用户与密钥 | `deploy` 存在、`authorized_keys` 与私钥权限/属主、known_hosts 权限与指纹 |
| 部署路径 | 根目录存在、`deploy` 可写（deploy_ssh 不建父目录） |
| 端到端 | 用服务用户的身份实际 SSH 一次 |

退出码非零表示有失败项。**把它当成"部署完成"的判定条件，而不是把文档勾完。**

## 7. 结论

### 7.1 这套平台解决什么

| 能力 | 实测结果 |
|---|---|
| 拉源码 | ✅ 不需要 Docker |
| 容器内跑构建脚本 | ✅ 需要 Docker |
| 制品登记（带 sha256） | ✅ |
| SSH 投递 + 软链切换 + 目标机执行 | ✅ 零停机 |
| 命令失败自动回滚 | ✅ |
| 人工审批门 | ✅ 暂停/批准 |
| 通知 | ✅ |

### 7.2 与 `agentforge-release` 的关系

| 维度 | Pipewright `deploy_ssh` | `agentforge-release` |
|---|---|---|
| 切流 | 零停机软链 | 软链 + `mv -T` |
| 回滚 | 内置 | 内置 + 健康门禁 |
| 迁移 | 需自己塞进重启命令 | 切流前执行 |
| sha256 | 上传时校验 | 读 `.sha256` 文件 |
| 保留版本 | 自动清理 | 保留 N 个 |
| 触发/审批/留痕 | ✅ | ❌ |

**重叠 80% 以上，不应同时使用。** Pipewright 强在编排（触发、审批、通知、留痕），
`agentforge-release` 强在部署细节（迁移顺序、健康门禁、版本保留）。取舍留到接生产时决定。

## 8. 当前状态

| 项 | 状态 |
|---|---|
| 安装、回环绑定、专用用户 | ✅ |
| SSH 隧道访问 | ✅ |
| 部署用户与密钥 | ✅ |
| 凭据 / 服务器 / 项目 / 流水线 | ✅ |
| 制品投递与远程执行 | ✅ |
| 审批门 | ✅ |
| 通知 | ✅ |
| 接生产（A/B，多主机扇出） | ⬜ 待生产拓扑恢复后接入 |

自环形态的限制：**部署工具与被部署目标同机，工具故障时无法自救**，仅用于演练。
