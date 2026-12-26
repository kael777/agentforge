# 开发日志

记录**做过什么、为什么这么做、踩了什么坑**。

和 `docs/plans/` 的区别：

| 目录 | 是什么 | 是否入库 |
|---|---|---|
| `docs/plans/` | 可执行手册：前置、命令、验收、回滚 | ❌ 含真实拓扑，本地维护 |
| `docs/logs/` | 事后记录：决策、坑、结果 | ✅ 已脱敏，随仓库发布 |

## 脱敏规则

日志里不出现：公网 IP、内网地址分配、公钥/私钥、办公网出口 IP、账号密码。
需要指代时用 `基建`、`应用 A`、`应用 B`。

## 验收台账

- [verification.md](./verification.md)：每次测试**通过后**追加一行，记录环境、检查项、验证方式、结果。
  失败的记录留在对应 Step 的日志里（那里有现象与排查过程）。

## 索引

| Step | 文件 | 完成日期 | 一句话 |
|---|---|---|---|
| 3 | [step-03-deploy.md](./step-03-deploy.md) | 2026-11-13 | 手工部署上线：数据库、发布目录、Nginx/TLS、验收、固化发布脚本 |
| 3.6 | [step-03-pipewright.md](./step-03-pipewright.md) | 2026-12-11 | Pipewright 编排演练：安装、制品投递、审批门、通知 |
| 4 | [step-04-install.md](./step-04-install.md) | 2026-12-11 | **安装手册**：从零到看板，前置了所有已知坑 |
| 4 | [step-04-observability.md](./step-04-observability.md) | 2026-12-11 | 实施记录：四个小步、六个坑、结论与遗留 |
| 5 | [step-05-install.md](./step-05-install.md) | 2026-12-11 | **安装手册**：Telegram 通知 + Kuma 三个监控 |
| 5 | [step-05-alerting.md](./step-05-alerting.md) | 2026-12-11 | 实施记录：从 300 行脚本演进到 Kuma 三条监控 |
| 6 | [step-06-install.md](./step-06-install.md) | 2026-12-12 | **安装手册**：Restic 备份、校验与恢复演练 |
| 6 | [step-06-backup.md](./step-06-backup.md) | 2026-12-11 | 实施记录：五个作业、八条坑、验证状态与遗留 |
| 7 | [step-07-incident.md](./step-07-incident.md) | 2026-12-11 | 只读排障取证：查询通道、取证工具、为什么暂不启用自动触发 |
| 8 | [step-08-reliability.md](./step-08-reliability.md) | 2026-12-25 | 8.1～8.7 本地验收，含独立发布脚本回滚、备份时效告警和双版本恢复演练。未部署到生产 |
| 9 · 学习记录 | [step-09-tdd-inventory.md](./step-09-tdd-inventory.md) | 2026-12-26 | 用三实例缺测案例讲解 TDD、资源清单、观测状态和 Agent 查询范围 |
| 2 | [step-02-security-baseline.md](./step-02-security-baseline.md) | 2026-10-28 | 后端安全基线、WebSocket 服务、三模板一键生成 |
| 1 | [step-01-network.md](./step-01-network.md) | 2026-10-29 | 跨服务商 WireGuard 组网、SSH 与防火墙基线 |

> 实际执行顺序是 2 → 1：代码侧先做完，再上真机。原因见 step-01 开头。
