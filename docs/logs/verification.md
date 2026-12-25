# 验收台账

每次测试**通过后**追加一行。目的不是好看，是能回答两个问题：

1. 这个控制/功能，最后一次被证明有效是什么时候？
2. 出了问题时，上一次"好的状态"在哪里？

规则：

- 只记**通过的**；失败的进对应 Step 的日志（那里有完整现象与排查过程）
- 一行一条，写清**环境**和**怎么验证的**，不接受"应该没问题"
- 改动涉及某个控制时，回来补一条新的验证记录，不要修改历史行

| 日期 | 环境 | 检查项 | 验证方式 | 结果 |
|---|---|---|---|---|
| 2026-11-13 | 生产 A | 站点 HTTPS 可访问 | `curl https://<域名>/healthz` | `{"status":"ok"}` |
| 2026-11-13 | 生产 A | 管理端点不从公网暴露 | `/readyz` `/metrics` `/version` | 均 404 |
| 2026-11-13 | 生产 A | 安全响应头 | `curl -I /` | CSP / X-Frame-Options / nosniff / Referrer-Policy / HSTS 均在 |
| 2026-11-13 | 生产 A | 入口文档不被缓存 | `curl -I /` | `Cache-Control: no-cache` |
| 2026-11-13 | 生产 A | 注册 → 登录 → 受保护接口 | API 调用 | 201 / token 380 字符 / `/users/me` 返回本人邮箱 |
| 2026-11-13 | 生产 A | 无 token 访问受保护接口 | `GET /api/v1/users/me` | 401 |
| 2026-11-13 | 生产 A | 登录限流 | 连发 12 次错误登录 | 第 5 次起 429（前几次已消耗配额） |
| 2026-11-13 | 生产 A | WebSocket 全链路 | `wss://<域名>/ws` | 取票、订阅、广播、心跳、错误帧、关闭码 1000 均正常 |
| 2026-11-13 | 生产 A | 票据单次使用 | 断开后用同一票据重连 | 被拒（HTTP 401） |
| 2026-12-11 | 测试机 | 只监听回环 | `ss -tlnp \| grep 8080` | `127.0.0.1:8080` |
| 2026-12-11 | 测试机 | 凭据库可用 | journal | `Master key loaded; credential vault is available` |
| 2026-12-11 | 测试机 | 管理员可登录 | 浏览器（SSH 隧道） | 成功进入控制台 |
| 2026-12-11 | 测试机 | 公网不可达 | `Test-NetConnection <公网IP> -Port 8080` | `TcpTestSucceeded: False` |
| 2026-12-11 | 测试机 | 服务以专用用户运行 | `systemctl show pipewright -p User` | `User=pipewright` |
| 2026-12-11 | 测试机 | 部署密钥可登录目标用户 | `ssh -i id_ed25519 deploy@127.0.0.1 'echo CONNECT-OK'` | `CONNECT-OK` |
| 2026-12-11 | 测试机 | known_hosts 与本机主机密钥一致 | 比对 `ssh-keygen -lf` | ED25519 指纹相同 |
| 2026-12-11 | 测试机 | 私钥与 authorized_keys 权限 | `ls -l` | 私钥 600、authorized_keys 600 且属主 `deploy` |
| 2026-12-11 | 测试机 | 切服务用户后 master key 仍可读 | `sudo -u pipewright cat master.key` | `readable`，界面红条消失 |
| 2026-12-11 | 测试机 | SSH 私钥可入库且不回显 | 界面 + 审计日志 | 列表显示掩码，审计记录创建 |
| 2026-12-11 | 测试机 | 服务器登记并可由平台连通 | 界面「测试连接」 | 成功，504ms，返回内核版本 |
| 2026-12-11 | 测试机 | 容器内脚本可执行 | 流水线 script 节点 | `alpine:3.20` 起来，输出 hostname / uname / drill 文件 |
| 2026-12-11 | 测试机 | 制品登记并可下载 | 运行详情「构建产物」 | 13 B，带 sha256 |
| 2026-12-11 | 测试机 | 制品可投递并在目标机执行 | deploy_ssh 节点 | 上传校验 13/13 字节，命令在 `current` 目录执行 |
| 2026-12-11 | 测试机 | 零停机切换软链 | `readlink -f /opt/app/current` | 指向 `/opt/app/releases/<runId>` |
| 2026-12-11 | 测试机 | 审批门会暂停并等待批准 | 流水线运行 | 日志 `阶段「部署」等待人工审批` → `审批通过,继续执行` |
| 2026-12-11 | 测试机 | 部署命令失败触发自动回滚 | 故意写错命令后运行 | `current` 被指回上一个成功版本 |
| 2026-12-11 | 测试机 | 三段流水线完整成功 | 源码 → 构建 → 部署 | 7s，部署阶段带「门控」标记 |
| 2026-12-11 | 测试机 | 通知渠道可发出消息 | 流水线 notify 节点 | 收到通知消息 |
| 2026-12-11 | 测试机 | 三段流水线 + 审批 + 通知完整成功 | 端到端运行 | 全部阶段通过 |
| 2026-12-11 | 生产 A/B | wg 隧道恢复到新 hub | hub `wg show` + 双向 ping | 两个 peer 均有 handshake，A↔B 经 hub 可达 |
| 2026-12-11 | 基建（新 hub） | 观测组件上线 | `docker compose ps` | loki/prometheus/grafana/authproxy 全部 healthy |
| 2026-12-11 | 基建 | 写入端口只在 wg 地址 | `ss -tlnp` | `<hub>:3100`、`<hub>:9091`、`127.0.0.1:3000` |
| 2026-12-11 | 基建 | 写入需要认证 | 无凭据 POST | loki 401、prom 401 |
| 2026-12-11 | 基建 | Grafana 健康 | `/api/health` | 200 |
| 2026-12-11 | 生产 A | Alloy 指标推送 | `up{site="app"}` | `app=agentforge-api`、`instance=app-a`，值为 1 |
| 2026-12-11 | 生产 A | Alloy 日志推送 | Loki `label/app/values` | `["agentforge-api","agentforge-ws"]` |
| 2026-12-11 | 基建 | 写入认证三条都过 | 无凭据/错凭据/对凭据 | 401 / 401 / 400 |
| 2026-12-11 | 基建 | Grafana 看板可打开 | provision 的 agentforge-overview | 六个面板正常渲染，日志流有数据 |
| 2026-12-11 | 基建 | 制造错误能在日志里立刻看到 | 打 20 次 404 后查 Loki | 数秒内出现对应条目与日志量尖峰 |
| 2026-12-11 | 基建 | Telegram 通知可达 | Bot API `sendMessage` | `{"ok":true}`，手机收到 |
| 2026-12-11 | 基建 | Kuma 三条监控全绿 | 界面 | 主机存活 / api 登录 / api 存活 均正常 |
| 2026-12-11 | 生产 A | 停服务 2 分钟内告警 | `systemctl stop agentforge-api` | 收到两条宕机通知，主机监控仍绿 |
| 2026-12-11 | 生产 A | 恢复后收到恢复通知 | `systemctl start agentforge-api` | 1 分钟内收到恢复消息 |
| 2026-12-11 | B（实验库） | restic 仓库可被多客户端访问 | hub 与 B 各自 `restic snapshots` | 同一仓库 ID `36e1f971` |
| 2026-12-11 | B | 多库 dump 成功 | `agentforge-backup mysql` | `clinic`+`mistake_book` 28.1 MiB → 3.84 MiB |
| 2026-12-11 | B | dump 失败不产生快照 | 传错参数跑一次 | 退出码 7，快照数未增加 |
| 2026-12-11 | B | systemd 定时器可触发 | `systemctl start agentforge-backup@mysql.service` | 成功，快照增至 2 条 |
| 2026-12-11 | 基建 | 只读通道权限分离 | 三条 curl | 只读可查、只读不能写、写入不能查，均 401/成功符合预期 |
| 2026-12-11 | 基建 | 取证报告五项齐全 | `agentforge-incident --app agentforge-api` | 抓取目标/5xx/P95/错误日志/最近备份 全部取到 |
| 2026-12-25 | 本地 Docker，无外网 | 发布、卷恢复、备份时效、取证 | `python devops/tests/run.py` | 32 项通过。systemd、Compose 服务和通知使用测试替身 |
| 2026-12-25 | 本地 Docker，MySQL 5.7.44 | 合成双库恢复，含导出失败用例 | `python devops/scripts/restore-drill.py --mysql 5.7.44` | 仅产生一条有效快照。恢复至登录、Todo、WS 验证通过 22.03 秒 |
| 2026-12-25 | 本地 Docker，MySQL 8.4.11 | 合成双库恢复，含导出失败用例 | `python devops/scripts/restore-drill.py --mysql 8.4.11` | 仅产生一条有效快照。恢复至登录、Todo、WS 验证通过 27.33 秒 |
