#!/usr/bin/env bash
# agentforge-probe —— 交叉探针
#
# 装在应用机（A）上，由 systemd timer 每分钟跑一次。三个作用：
#   1. 探就绪：本机管理端口 /readyz，判断数据库是否可用
#   2. 探业务：用探测账号真正登录一次，再带 token 读一次 /users/me
#   3. 探实时服务：本机 /healthz（Kuma 从 hub 探不到回环端口）
#   4. 探监控自己：能不能连上 hub 的写入端口
#
# 为什么需要第 3 条：监控链路挂了之后，Grafana 和 Uptime Kuma 都在 hub 上，
# 没人会告诉你"没有数据"。这条从应用机反向探测 hub，是唯一不依赖 hub 的判断。
#
# 只在**状态发生变化**时发通知，避免每分钟一条消息。
#
# 用法：
#   agentforge-probe            正常执行一次
#   agentforge-probe --verbose  打印每项结果
set -uo pipefail

CONF="${PROBE_CONF:-/etc/agentforge/probe.env}"
STATE_DIR="${STATE_DIR:-/var/lib/agentforge-probe}"
VERBOSE=0
[[ "${1:-}" == "--verbose" ]] && VERBOSE=1

[[ -r "$CONF" ]] || { echo "读不到 $CONF" >&2; exit 2; }
# shellcheck disable=SC1090
set -a; . "$CONF"; set +a

: "${BASE_URL:?BASE_URL 未配置}"
: "${API_MGMT:?API_MGMT 未配置}"
: "${WS_MGMT:?WS_MGMT 未配置}"
: "${PROBE_EMAIL:?PROBE_EMAIL 未配置}"
: "${PROBE_PASSWORD:?PROBE_PASSWORD 未配置}"
: "${HUB_READY_URL:?HUB_READY_URL 未配置}"
WEBHOOK_FILE="${WEBHOOK_FILE:-/etc/agentforge/feishu-webhook}"

mkdir -p "$STATE_DIR"

say() { ((VERBOSE)) && printf '%s\n' "$*"; return 0; }

notify() {
  local status="$1" text="$2"
  [[ -r "$WEBHOOK_FILE" ]] || { echo "跳过通知：读不到 $WEBHOOK_FILE" >&2; return 0; }
  local hook
  hook="$(tr -d '\r\n' < "$WEBHOOK_FILE")"
  [[ -n "$hook" ]] || return 0

  local payload
  if command -v python3 >/dev/null 2>&1; then
    payload="$(printf '%s' "【${status}】${text}
主机：$(hostname)
时间：$(date '+%Y-%m-%d %H:%M:%S %Z')" | python3 -c '
import json,sys
print(json.dumps({"msg_type":"text","content":{"text":sys.stdin.read()}}, ensure_ascii=False))
')"
  else
    # 没有 python3 时退化为纯文本 payload，牺牲格式但保证能发出去
    payload="{\"msg_type\":\"text\",\"content\":{\"text\":\"${status} ${text}\"}}"
  fi

  curl -fsS -m 10 -X POST "$hook" -H 'Content-Type: application/json' -d "$payload" >/dev/null \
    || echo "通知发送失败" >&2
}

# 记录状态并在变化时通知。返回 0 表示检查通过。
report() {
  local name="$1" ok="$2" detail="$3"
  local file="$STATE_DIR/$name"
  local prev="unknown"
  [[ -f "$file" ]] && prev="$(cat "$file")"
  local now="ok"
  ((ok)) || now="fail"

  if [[ "$now" != "$prev" ]]; then
    printf '%s' "$now" > "$file"
    if [[ "$now" == "fail" ]]; then
      notify "FAILED" "探针失败：${name}
${detail}"
    else
      notify "RECOVERED" "探针恢复：${name}"
    fi
  fi
  say "  ${name}: ${now}  ${detail}"
}

fail_all=0

# ---- 1. 就绪（本机，绕过公网）
code="$(curl -s -o /dev/null -m 5 -w '%{http_code}' "http://$API_MGMT/readyz" 2>/dev/null || echo 000)"
[[ "$code" == "200" ]] || fail_all=1
report "readyz" "$([[ "$code" == "200" ]] && echo 1 || echo 0)" "HTTP $code"

# ---- 2. 业务：登录 + 读自己
token="$(curl -s -m 10 -X POST "$BASE_URL/api/v1/auth/login" \
  -H 'Content-Type: application/json' \
  -d "{\"email\":\"$PROBE_EMAIL\",\"password\":\"$PROBE_PASSWORD\"}" \
  | python3 -c 'import json,sys; print(json.load(sys.stdin).get("token",""))' 2>/dev/null || true)"

if [[ -n "$token" ]]; then
  me_code="$(curl -s -o /dev/null -m 10 -w '%{http_code}' \
    -H "Authorization: Bearer $token" "$BASE_URL/api/v1/users/me" 2>/dev/null || echo 000)"
  [[ "$me_code" == "200" ]] || fail_all=1
  report "business" "$([[ "$me_code" == "200" ]] && echo 1 || echo 0)" "login ok, me HTTP $me_code"
else
  fail_all=1
  report "business" 0 "登录失败"
fi

# ---- 3. 实时服务存活（本机回环，Kuma 从 hub 探不到）
code="$(curl -s -o /dev/null -m 5 -w '%{http_code}' "http://$WS_MGMT/healthz" 2>/dev/null || echo 000)"
[[ "$code" == "200" ]] || fail_all=1
report "ws" "$([[ "$code" == "200" ]] && echo 1 || echo 0)" "HTTP $code"

# ---- 4. 监控自身：能否连到 hub 的写入端口
hub_code="$(curl -s -o /dev/null -m 5 -w '%{http_code}' "$HUB_READY_URL" 2>/dev/null || echo 000)"
[[ "$hub_code" == "200" ]] || fail_all=1
report "hub" "$([[ "$hub_code" == "200" ]] && echo 1 || echo 0)" "HTTP $hub_code"

exit "$fail_all"
