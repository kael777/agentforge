#!/usr/bin/env bash
# agentforge-gateway-install —— 一条命令装好告警入口
#
# 做四件事：
#   1. 生成/复用 token，写 /etc/agentforge/gateway.conf
#   2. 写监控项到 app 的映射 /etc/agentforge/incidents.map
#   3. 装脚本与 systemd unit，启动服务
#   4. 打印要粘进 Kuma 的 Webhook URL
#
# 幂等：重复执行不会换掉已有 token（换了 Kuma 那边要跟着改）。
set -uo pipefail

SOURCE="${AGENTFORGE_SOURCE:-/opt/agentforge-src}"
BIND_DEFAULT="10.88.0.1:8088"
APP_DEFAULT="agentforge-api"

log() { printf '[install] %s\n' "$*"; }
die() { printf '[install] 错误：%s\n' "$*" >&2; exit 1; }

((EUID == 0)) || die "需要 root"

# ---------------------------------------------------------------- 1. token + 配置
mkdir -p /etc/agentforge
chmod 755 /etc/agentforge

if [[ -f /etc/agentforge/gateway.conf ]]; then
  TOKEN="$(grep -E '^GATEWAY_TOKEN=' /etc/agentforge/gateway.conf | cut -d= -f2-)"
  log "复用已有 token（长度 ${#TOKEN}）"
else
  TOKEN="$(openssl rand -hex 16)"
  log "生成新 token"
fi
[[ -n "$TOKEN" ]] || die "token 为空"

cat > /etc/agentforge/gateway.conf <<EOF
GATEWAY_TOKEN=${TOKEN}
GATEWAY_BIND=${BIND_DEFAULT}
GATEWAY_COOLDOWN=1800
INCIDENT_MAP=/etc/agentforge/incidents.map
EOF
chmod 600 /etc/agentforge/gateway.conf

# ---------------------------------------------------------------- 2. 映射
if [[ ! -f /etc/agentforge/incidents.map ]]; then
  cat > /etc/agentforge/incidents.map <<EOF
# 格式：监控项名称 = app 标签（名称必须与 Kuma 里显示的一字不差）
# 空值 = 只转发告警原文，不做取证（用于"机器都不可达"这类查不到东西的场景）
api 登录 = ${APP_DEFAULT}
api 存活 = ${APP_DEFAULT}
A 主机存活 =
EOF
  log "写入映射文件（按 Kuma 里的监控项名称核对一遍）"
else
  log "映射文件已存在，跳过"
fi
chmod 644 /etc/agentforge/incidents.map

# ---------------------------------------------------------------- 3. 脚本与 unit
install -m 755 "$SOURCE/devops/scripts/agentforge-gateway.py" /usr/local/sbin/agentforge-gateway
install -m 755 "$SOURCE/devops/scripts/agentforge-incident.py" /usr/local/sbin/agentforge-incident
install -m 644 "$SOURCE/devops/scripts/backup_status.py" /usr/local/sbin/backup_status.py
install -m 644 "$SOURCE/devops/systemd/agentforge-gateway.service" /etc/systemd/system/agentforge-gateway.service
install -d -m 755 /var/lib/agentforge-gateway

command -v python3 >/dev/null || die "没有 python3"

systemctl daemon-reload
systemctl enable agentforge-gateway >/dev/null
systemctl restart agentforge-gateway
sleep 2

# ---------------------------------------------------------------- 4. 自检
echo
if systemctl is-active --quiet agentforge-gateway; then
  log "服务已启动"
else
  log "服务启动失败，看：journalctl -u agentforge-gateway -n 30"
  systemctl status agentforge-gateway --no-pager | head -12
  exit 1
fi

if curl -fsS -m 3 "http://${BIND_DEFAULT}/healthz" >/dev/null 2>&1; then
  log "健康检查通过"
else
  log "健康检查失败（绑定地址 ${BIND_DEFAULT} 是否可访问？）"
fi

echo
log "================ 把它粘进 Kuma ================"
cat <<EOF
设置 → 通知 → 新建
  类型：Webhook
  名称：incident-gateway
  Post URL：http://${BIND_DEFAULT}/incident?token=${TOKEN}
  Content Type：application/json

保存后，把「api 登录」「api 存活」「A 主机存活」三个监控项的
通知都加上 incident-gateway。

手工测一次：
  curl -s -XPOST 'http://${BIND_DEFAULT}/incident?token=${TOKEN}' \\
    -H 'Content-Type: application/json' \\
    -d '{"heartbeat":{"MonitorName":"api 登录","Status":"0","Msg":"手动测试"}}'
几秒后应该收到一份带证据的 Telegram 报告。
EOF
