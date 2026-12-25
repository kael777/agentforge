# Step 8 · 发布回滚、备份告警与恢复演练

2026-12-25 在 Windows 开发机和本地 Docker Linux 容器完成 8.1 至 8.7。没有连接生产机、访问真实备份仓库、启用线上定时器、发送外部通知或推送 Tag。生产验证另记为 8.8。

## 复现入口

从仓库根目录运行。需要 Python 3.10+、本地 Docker Linux 容器和项目指定的 Go 工具链。这里验证的是 linux/amd64。首次运行可能下载依赖和缺少的公共镜像。

```bash
python devops/tests/run.py
python devops/scripts/restore-drill.py
# 只验证一个源版本时可选
python devops/scripts/restore-drill.py --mysql 5.7.44
python devops/scripts/restore-drill.py --mysql 8.4.11
```

前两条也可用 `make test-ops` 与 `make restore-drill`。运维回归在无网络容器内运行，只读挂载脚本、测试和 unit 目录，用临时目录替代系统路径。恢复演练不读取项目 .env、宿主 MySQL、SSH、云存储或通知凭据。

## 8.1 发布回滚

[发布脚本](../../devops/scripts/agentforge-release)先验证制品，再迁移和切换软链。迁移失败不切流。切换后重启失败或健康检查超时进入同一回滚流程。

| 情况 | 最终状态 | 通知 |
|---|---|---|
| 新版本重启与健康检查通过 | 新版本生效，退出 0 | SUCCESS |
| 新版本失败，旧版本重启且健康 | 旧版本生效，本次发布仍返回非零 | ROLLBACK |
| 首次发布无旧版本、回切失败、旧版本重启失败或不健康 | 返回非零，需要人工处理 | FAILED |

健康检查沿用环境文件里的 API 与 WS 端点。完全没有地址时只能检查 systemd 进程状态。数据库迁移必须兼容前一版，回滚不会撤销数据库变更。

[Release 工作流](../../.github/workflows/release.yml)只合并平台制品，排除 Web 中间产物。[校验脚本](../../devops/scripts/release-checksums.sh)要求五个非空归档，生成并验证 `checksums.txt` 和每包的 `.sha256`。部署端可使用 `--require-checksum`。完整包使用自身的 `web/dist/index.html`，仅后端包才沿用前版 Web。脚本测试使用真实归档和软链，模拟 systemd、健康探针和通知，不等同于线上发布。

## 8.2 卷备份

[备份脚本](../../devops/scripts/agentforge-backup.sh)在停止服务前检查两个卷。只登记当时正在运行的 Grafana 和 Kuma。无论第二次停止失败、导出出错、收到 TERM/INT/HUP 或正常退出，都会尝试恢复已登记的服务。服务带健康检查时等待 healthy，其他情况检查 running，每个服务最长等待 120 秒。一个恢复失败仍会尝试另一个。恢复失败会返回非零并走备份失败通知。

SIGKILL、断电和宿主机崩溃无法运行退出处理。异常重启后单独核对两个 Compose 服务的运行状态、监控页面和最近快照。配置作业若找不到任何备份路径也会报错。

## 备份时效清单

8.3 引入[示例清单](../../devops/backup-policy.example.json)与[查询模块](../../devops/scripts/backup_status.py)。实际配置放在 hub 的 `/etc/agentforge/backup-policy.json`。本地自定义清单可放在 Git 忽略的 `devops/backup-policy.json`，用 `BACKUP_POLICY` 指定路径。示例中的主机和服务均为占位值。

| 字段 | 如何填写 |
|---|---|
| host | 快照的 hostname，备份脚本使用短主机名 |
| tag | config、mysql 或 volumes，每条规则只监控一种 |
| path | 可选，精确匹配快照 paths 中的一个完整路径。两个卷分别配置，避免互相掩盖。多库 dump 形如 `/mysql/db-b/app+extra.sql` |
| max_age_hours | 正整数。示例每日 30 小时、每周 192 小时，给调度和传输留余量 |
| apps | 取证用的 app 标签列表。省略时该条只参加定时检查。按实际标签填写，如 api 或 agentforge-api |

一次读取快照列表，按各规则取最新匹配项。无快照、超期、时间在未来、无效清单、Restic 失败都会使作业失败。只有失败时才尝试发送通知，沿用 `notify.conf`。未配置通道时只记录日志。每次检查都会重新报告尚未解决的故障。

例如，若服务器的抓取标签是 `agentforge-api`，请把相应规则的 apps 写成 `["agentforge-api"]`。数据库主机与应用主机不必同名。若只有部分规则已对应实际任务，应删去其余示例规则，避免无关告警。

[定时器](../../devops/systemd/agentforge-backup-freshness.timer)每小时第 45 分钟触发，随机延迟最多两分钟。应在独立于被检查主机的 hub 上运行。hub 本身宕机或该检查定时器被关闭仍需要外部监控。

未来部署时，在目标机准备清单、Restic 与通知配置，先核对实际快照的 host、tags、paths，再预览安装计划。生产操作需另行安排。

```bash
bash devops/scripts/agentforge-bootstrap.sh --role hub --with-incident --with-freshness --dry-run
```

只有显式传入 `--with-freshness` 才会在 hub 启用时效检查。更新已有机器时，备份和取证入口旁都要放置 `backup_status.py`。单独运行 `agentforge-backup freshness` 会按配置发送失败通知。仅检查输出可在已经加载 Restic 环境的终端运行 `python3 /usr/local/sbin/backup_status.py`。后者正常返回 0，存在异常快照返回 1，清单或仓库查询失败返回 2。停用此检查只需停用对应的 freshness timer，原备份任务不受影响。

## 8.4 取证

`agentforge-incident --app api --window 1h --json --no-notify` 会把同一窗口用于日志、5xx 和 P95。`up` 仍为当前状态，备份依据各规则自己的时限。没有流量时不计算占比，非有限延迟标记为无有效样本。部分目标无法采集时跳过聚合指标。按 app 选择所有有关的备份规则，未映射时明确报告缺少证据。调用者应读取 JSON 中各项的 `ok`，报告生成成功并不表示证据齐全。

## 双版本恢复演练

8.5 的[演练脚本](../../devops/scripts/restore-drill.py)构建项目实际的 API、WS 和迁移二进制，使用 Restic 0.20.0。容器禁用外网，不映射宿主端口。[业务探针](../../devops/tests/drill_probe.py)共享一次性实例的网络命名空间，访问容器回环地址。

1. 创建空 MySQL 和两个合成库，连续执行两次迁移，注册两个账号，保存一条包含中文和 emoji 的 Todo。
2. 用实际备份脚本导出一个不存在的库，要求非零退出。再导出两个测试库，断言最终只有一条 MySQL 快照，执行 `restic check --read-data`。
3. 将临时仓库复制到内存并销毁源实例。创建同版本的全新实例，按快照 ID 取回 SQL 并导入。此方式仅适用于小型合成数据。
4. 核对用户、Todo、迁移数量与第二库的标记值。用原账号重新登录，验证原 Todo 的 ID、UTF-8 文本、另一账号访问返回 404、WS 握手返回 101、重放同一票据返回 401。
5. 输出 JSON 结果并删除本次容器和匿名卷。已下载的镜像保留以便复跑。

| 2026-12-25 本地复跑 | SQL 大小 | 恢复至业务验证通过 | 单版本全程 |
|---|---:|---:|---:|
| MySQL 5.7.44 | 5,315 B | 22.03 秒 | 52.19 秒 |
| MySQL 8.4.11 | 5,561 B | 27.33 秒 | 58.66 秒 |

恢复计时从新建目标容器开始，包含初始化、还原和业务探针。全程包含生成数据、失败用例、备份和清理，未计首次拉镜像或编译。小数据量结果不能用作生产 RTO。首次调试发现 MySQL 5.7 初始化会受全局 MYSQL_PWD 影响，现仅在运行客户端查询时传入。

## 8.6 测试与 CI

本地 32 项运维回归通过。覆盖发布、回滚、校验、监控服务恢复、快照选择、时效告警、取证窗口和异常指标。告警验证使用本地替身。原项目测试、两模块 vet 和构建、前端 lint 与构建通过。

[CI](../../.github/workflows/ci.yml)新增 operations 与 restore-drill，恢复演练按数据库版本分开运行。实际 GitHub Actions、Linux systemd 的定时触发、外部通知送达仍需单独验证。

## 8.7 文档与交接

更新了[服务清单](../services.md)、[安装手册](step-06-install.md)、[验收台账](verification.md)和首次启动步骤。保留 Step 6、7 的历史状态。后续 8.8 需对真实备份做隔离恢复、检查计时器和通知送达、验证生产部署审批与回滚。
