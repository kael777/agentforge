#!/usr/bin/env bash
# agentforge-webhook-handler —— Kuma 告警的接收入口（socket 激活，无常驻进程）
#
# 由 agentforge-gateway.socket 的 Accept=yes 启动：内核持有监听端口，
# 每来一个连接就 fork 一个本脚本，处理完就退出。**空闲时零进程。**
#
# 流程：
#   1. 从 stdin（就是那个连接）读 HTTP 请求
#   2. **先回 200**——Kuma 超时很短，不能让它等取证
#   3. 校验 token → 从 Kuma 的 JSON 里取监控项名称 → 查映射拿 app 标签
#   4. 冷却期内不重复（避免多条监控同时告警刷屏）
#   5. 调 agentforge-incident 拿报告，统一由本脚本发 Telegram
#
# 为什么报告不由 incident 自己发：incident 是通用工具（手工也能跑），
# 通知策略属于入口层。这里用 --no-notify 取回文本，由入口决定发不发。
set -uo pipefail
export LC_ALL=C

CONF="${GATEWAY_CONF:-/etc/agentforge/gateway.conf}"
MAP_FILE="${INCIDENT_MAP:-/etc/agentforge/incidents.map}"
NOTIFY_CONF="${NOTIFY_CONF:-/etc/agentforge/notify.conf}"
STATE_DIR="${GATEWAY_STATE:-/var/lib/agentforge-gateway}"
INCIDENT_BIN="${INCIDENT_BIN:-/usr/local/sbin/agentforge-incident}"

log() { printf '<6>%s agentforge-gateway: %s\n' "$(date '+%F %T')" "$*" >&2; }
conf_get() { sed -n "s/^$1=//p" "$CONF" 2>/dev/null | head -1 | tr -d '\r\n'; }

send_tg() {
  local text="$1"
  local tok chat
  tok="$(sed -n 's/^TELEGRAM_TOKEN=//p' "$NOTIFY_CONF" 2>/dev/null | head -1 | tr -d '\r\n')"
  chat="$(sed -n 's/^TELEGRAM_CHAT_ID=//p' "$NOTIFY_CONF" 2>/dev/null | head -1 | tr -d '\r\n')"
  if [[ -z "$tok" || -z "$chat" ]]; then
    log "未配置 Telegram，报告只写日志"
    return 0
  fi
  printf '%s' "$text" | TG_TOKEN="$tok" TG_CHAT="$chat" python3 -c '
import json, os, sys, urllib.request
text = sys.stdin.read()[:4000]
body = json.dumps({"chat_id": os.environ["TG_CHAT"], "text": text,
                   "disable_web_page_preview": True}, ensure_ascii=False).encode()
req = urllib.request.Request(
    "https://api.telegram.org/bot" + os.environ["TG_TOKEN"] + "/sendMessage",
    data=body, headers={"Content-Type": "application/json"})
try:
    urllib.request.urlopen(req, timeout=15).read()
except Exception as exc:
    print("telegram send failed:", exc, file=sys.stderr)
' || log "Telegram 发送失败"
}

# ---------------------------------------------------------------- 读请求
read -r request_line || { log "空连接"; exit 0; }
request_line="${request_line%$'\r'}"

declare -A headers=()
while IFS= read -r line; do
  line="${line%$'\r'}"
  [[ -z "$line" ]] && break
  key="${line%%:*}"
  value="${line#*:}"
  value="${value#"${value%%[![:space:]]*}"}"
  headers["${key,,}"]="$value"
done

content_length="${headers[content-length]:-0}"
[[ "$content_length" =~ ^[0-9]+$ ]] || content_length=0
body=""
if (( content_length > 0 && content_length <= 65536 )); then
  IFS= read -r -N "$content_length" body || true
fi

# ---------------------------------------------------------------- 先回 200
printf 'HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 2\r\nConnection: close\r\n\r\n{}'

# ---------------------------------------------------------------- 路由与鉴权
method="${request_line%% *}"
target="${request_line#* }"; target="${target%% *}"

[[ "$method" == "POST" ]] || { log "忽略 $method"; exit 0; }

path="${target%%\?*}"
query=""
[[ "$target" == *"?"* ]] && query="${target#*\?}"
[[ "$path" == "/incident" ]] || { log "忽略路径 $path"; exit 0; }

token_conf="$(conf_get GATEWAY_TOKEN)"
token_given=""
case "$query" in
  *token=*) token_given="${query#*token=}"; token_given="${token_given%%&*}" ;;
esac
if [[ -z "$token_conf" || "$token_given" != "$token_conf" ]]; then
  log "token 不匹配，拒绝"
  exit 0
fi

# ---------------------------------------------------------------- 解析 payload
parsed="$(printf '%s' "$body" | python3 -c '
import json, sys
try:
    payload = json.load(sys.stdin)
except Exception:
    print(""); print(""); print(""); sys.exit(0)
hb = payload.get("heartbeat") or payload
clean = lambda v: str(v or "").replace("\t", " ").replace("\n", " ")
print(clean(hb.get("MonitorName") or hb.get("monitor") or hb.get("app")))
print(clean(hb.get("Status") or hb.get("status")))
print(clean(hb.get("Msg") or hb.get("msg"))[:300])
' 2>/dev/null || true)"

name="$(sed -n '1p' <<< "$parsed")"
status="$(sed -n '2p' <<< "$parsed")"
msg="$(sed -n '3p' <<< "$parsed")"

if [[ -z "$name" ]]; then
  log "payload 缺少监控项名称，忽略"
  exit 0
fi

case "${status,,}" in
  up|1|ok|recovered) log "忽略恢复通知：$name"; exit 0 ;;
esac

# ---------------------------------------------------------------- 映射
app=""
if [[ -r "$MAP_FILE" ]]; then
  app="$(awk -F'=' -v want="$name" '
    { gsub(/^[ \t]+|[ \t]+$/, "", $1); gsub(/^[ \t]+|[ \t]+$/, "", $2) }
    $1 == want { print $2; exit }
  ' "$MAP_FILE")"
fi

if [[ -z "$app" ]]; then
  log "「$name」未配置映射，只转发原始告警"
  send_tg "🔔 告警：${name}
${msg}

（未配置取证映射，仅转发原文）"
  exit 0
fi

# ---------------------------------------------------------------- 冷却
mkdir -p "$STATE_DIR"
safe="$(printf '%s_%s' "$name" "$app" | tr -c 'a-zA-Z0-9_.-' '_' | cut -c1-80)"
state_file="$STATE_DIR/$safe"
cooldown="$(conf_get GATEWAY_COOLDOWN)"; cooldown="${cooldown:-1800}"
now="$(date +%s)"
if [[ -f "$state_file" ]]; then
  last="$(cat "$state_file" 2>/dev/null || echo 0)"
  [[ "$last" =~ ^[0-9]+$ ]] || last=0
  if (( now - last < cooldown )); then
    log "冷却中，跳过：$name（剩余 $(( cooldown - (now - last) )) 秒）"
    exit 0
  fi
fi
printf '%s' "$now" > "$state_file"

# ---------------------------------------------------------------- 取证并发送
log "触发取证：monitor=$name app=$app status=$status"
report="$("$INCIDENT_BIN" --app "$app" --alert "${name}:${status}" --window 15m --no-notify 2>&1)"
rc=$?
if (( rc != 0 )) || [[ -z "$report" ]]; then
  log "取证失败（exit=$rc），发送原始告警"
  send_tg "⚠️ 取证失败：${name}
app=${app}
${msg}"
  exit 0
fi

send_tg "🚨 ${name} 触发
$(printf '%s' "$report")"
log "报告已发送：$name"
exit 0
