#!/usr/bin/env bash
# agentforge-probe —— 交叉探针 + 告警聚合
#
# 装在应用机上，由 systemd timer 每分钟跑一次。
#
# 设计目标不是"多发告警"，而是"一条故障一条工单"：
#   - 同一次检查里所有失败**合并成一条**消息，不按检查项分开
#   - 连续 N 次失败才报（默认 2），避免网络抖动
#   - 同一故障**只报一次**，恢复时发一条带同一个 incident id 的 RESOLVED
#   - incident id 稳定（host + 失败项集合），便于 agent 去重、便于 KPI 统计
#   - 共享检查（hub 是否可达）只由 primary 角色上报，避免 N 台机器重复报同一个根因
#
# 消息格式刻意做成可解析的：agent 直接读 id / sev / checks 三个字段，
# 人不看正文也能从 id 判断是不是同一个事件。
#
# 用法：
#   agentforge-probe            执行一次
#   agentforge-probe --verbose  打印每项检测结果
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

THRESHOLD="${PROBE_THRESHOLD:-2}"          # 连续失败几次才告警
ROLE="${PROBE_ROLE:-primary}"              # primary 才上报共享检查
ESCALATE_SECONDS="${PROBE_ESCALATE:-1800}" # 持续失败多久再提醒一次
WEBHOOK_FILE="${WEBHOOK_FILE:-/etc/agentforge/feishu-webhook}"

CHECKS_DIR="$STATE_DIR/checks"
ACTIVE_FILE="$STATE_DIR/active"
mkdir -p "$CHECKS_DIR"

HOSTNAME_SHORT="$(hostname)"
say() { ((VERBOSE)) && printf '%s\n' "$*"; return 0; }

notify() {
  local text="$1"
  [[ -r "$WEBHOOK_FILE" ]] || { echo "跳过通知：读不到 $WEBHOOK_FILE" >&2; return 0; }
  local hook
  hook="$(tr -d '\r\n' < "$WEBHOOK_FILE")"
  [[ -n "$hook" ]] || return 0
  local payload
  if command -v python3 >/dev/null 2>&1; then
    payload="$(printf '%s' "$text" | python3 -c '
import json,sys
print(json.dumps({"msg_type":"text","content":{"text":sys.stdin.read()}}, ensure_ascii=False))
')"
  else
    payload="{\"msg_type\":\"text\",\"content\":{\"text\":\"probe alert on ${HOSTNAME_SHORT}\"}}"
  fi
  curl -fsS -m 10 -X POST "$hook" -H 'Content-Type: application/json' -d "$payload" >/dev/null \
    || echo "通知发送失败" >&2
}

# run_check <name> <ok 0/1> <detail>：维护连续失败计数并回显
run_check() {
  local name="$1" ok="$2" detail="$3"
  local file="$CHECKS_DIR/$name"
  local count=0
  [[ -f "$file" ]] && count="$(cat "$file")"
  if ((ok)); then
    printf '0' > "$file"
    count=0
  else
    count=$((count + 1))
    printf '%s' "$count" > "$file"
  fi
  say "  ${name}: ok=${ok} count=${count}  ${detail}"
  printf '%s' "$count"
}

DETAILS=""
add_detail() { DETAILS="${DETAILS}  $1"$'\n'; }
FAILED=()

# ---- 1. 就绪（本机回环）
code="$(curl -s -o /dev/null -m 5 -w '%{http_code}' "http://$API_MGMT/readyz" 2>/dev/null || echo 000)"
c="$(run_check readyz "$([[ "$code" == "200" ]] && echo 1 || echo 0)" "HTTP $code")"
if [[ "$code" != "200" ]] && (( c >= THRESHOLD )); then
  FAILED+=(readyz); add_detail "readyz  HTTP $code（数据库不可用或进程异常）"
fi

# ---- 2. 业务：登录 + 读自己
token="$(curl -s -m 10 -X POST "$BASE_URL/api/v1/auth/login" \
  -H 'Content-Type: application/json' \
  -d "{\"email\":\"$PROBE_EMAIL\",\"password\":\"$PROBE_PASSWORD\"}" \
  | python3 -c 'import json,sys; print(json.load(sys.stdin).get("token",""))' 2>/dev/null || true)"

if [[ -n "$token" ]]; then
  me_code="$(curl -s -o /dev/null -m 10 -w '%{http_code}' \
    -H "Authorization: Bearer $token" "$BASE_URL/api/v1/users/me" 2>/dev/null || echo 000)"
  ok=0; [[ "$me_code" == "200" ]] && ok=1
  c="$(run_check business "$ok" "login ok, me HTTP $me_code")"
  if (( ok == 0 && c >= THRESHOLD )); then
    FAILED+=(business); add_detail "business  登录成功但 /users/me 返回 $me_code"
  fi
else
  c="$(run_check business 0 "登录失败")"
  if (( c >= THRESHOLD )); then
    FAILED+=(business); add_detail "business  登录失败（限流？密码错？接口 5xx？）"
  fi
fi

# ---- 3. 实时服务（本机回环）
code="$(curl -s -o /dev/null -m 5 -w '%{http_code}' "http://$WS_MGMT/healthz" 2>/dev/null || echo 000)"
c="$(run_check ws "$([[ "$code" == "200" ]] && echo 1 || echo 0)" "HTTP $code")"
if [[ "$code" != "200" ]] && (( c >= THRESHOLD )); then
  FAILED+=(ws); add_detail "ws  HTTP $code"
fi

# ---- 4. 监控自身（共享检查，只由 primary 上报）
if [[ "$ROLE" == "primary" ]]; then
  : "${HUB_READY_URL:?HUB_READY_URL 未配置}"
  hub_code="$(curl -s -o /dev/null -m 5 -w '%{http_code}' "$HUB_READY_URL" 2>/dev/null || echo 000)"
  c="$(run_check hub "$([[ "$hub_code" == "200" ]] && echo 1 || echo 0)" "HTTP $hub_code")"
  if [[ "$hub_code" != "200" ]] && (( c >= THRESHOLD )); then
    FAILED+=(hub)
    add_detail "hub  HTTP $hub_code（监控链路不可达；Grafana/Kuma 都在 hub 上，这条是唯一信号）"
  fi
else
  say "  hub: 跳过（本机 role=$ROLE，共享检查由 primary 上报）"
fi

# ---- 汇总与通知
active_id=""; active_since=0
if [[ -f "$ACTIVE_FILE" ]]; then
  IFS='|' read -r active_id active_since _ < "$ACTIVE_FILE"
fi
now="$(date +%s)"

if ((${#FAILED[@]} > 0)); then
  checks="$(IFS=,; echo "${FAILED[*]}")"
  incident_id="${HOSTNAME_SHORT}:${checks}"
  sev="P1"; [[ "$checks" == "hub" ]] && sev="P2"

  if [[ "$incident_id" == "$active_id" ]]; then
    if (( now - active_since >= ESCALATE_SECONDS )); then
      notify "[STILL OPEN] id=${incident_id} sev=${sev}
host=${HOSTNAME_SHORT} role=${ROLE}
持续 $(( (now - active_since) / 60 )) 分钟仍未恢复

checks:
${DETAILS}"
      printf '%s|%s|%s' "$incident_id" "$now" "$checks" > "$ACTIVE_FILE"
    fi
    say "同一故障持续中，不重复通知（id=$incident_id）"
  else
    notify "[INCIDENT] id=${incident_id} sev=${sev}
host=${HOSTNAME_SHORT} role=${ROLE}
first_seen=$(date -u +%Y-%m-%dT%H:%M:%SZ)

checks:
${DETAILS}
排查入口：hub 的 Grafana 日志面板按 app/instance 过滤；hub 自身不可达时直接登录主机。"
    printf '%s|%s|%s' "$incident_id" "$now" "$checks" > "$ACTIVE_FILE"
  fi
  exit 1
fi

# ---- 全部恢复
if [[ -n "$active_id" ]]; then
  duration=$(( now - active_since ))
  notify "[RESOLVED] id=${active_id} sev=-
host=${HOSTNAME_SHORT}
持续 $(( duration / 60 )) 分钟后恢复
resolved_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  rm -f "$ACTIVE_FILE"
  say "已恢复，发送 RESOLVED（id=$active_id，历时 $((duration/60)) 分钟）"
else
  say "全部正常"
fi
exit 0
