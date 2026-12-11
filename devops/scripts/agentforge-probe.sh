#!/usr/bin/env bash
# agentforge-probe —— 交叉探针（支持多服务）
#
# 输入是渲染出来的 /etc/agentforge/probe-services.json，由 devops/services.json 生成。
# 每个服务按自己的 checks 列表执行，incident 粒度是「服务 + 检查项集合」，
# 一次运行只在最后发一条汇总消息，不按服务刷屏。
#
# 设计要点：
#   - 连续 N 次失败才告警（PROBE_THRESHOLD，默认 2）
#   - 同一 incident 只报一次，恢复时发 RESOLVED，带同一 id 与持续时长
#   - hub 可达性只由 PROBE_ROLE=primary 上报，避免 N 台机器报同一根因
#   - 检查并行执行：15 个服务串行最坏要 75 秒，会超过定时器间隔
#
# 用法：
#   agentforge-probe            执行一次
#   agentforge-probe --verbose  打印每项结果
set -uo pipefail

CONF="${PROBE_CONF:-/etc/agentforge/probe.env}"
SERVICES_FILE="${PROBE_SERVICES:-/etc/agentforge/probe-services.json}"
STATE_DIR="${STATE_DIR:-/var/lib/agentforge-probe}"
VERBOSE=0
[[ "${1:-}" == "--verbose" ]] && VERBOSE=1

[[ -r "$CONF" ]] || { echo "读不到 $CONF" >&2; exit 2; }
[[ -r "$SERVICES_FILE" ]] || { echo "读不到 $SERVICES_FILE（先跑 render-observability.py）" >&2; exit 2; }
# shellcheck disable=SC1090
set -a; . "$CONF"; set +a

: "${PROBE_EMAIL:?PROBE_EMAIL 未配置}"
: "${PROBE_PASSWORD:?PROBE_PASSWORD 未配置}"

THRESHOLD="${PROBE_THRESHOLD:-2}"
ROLE="${PROBE_ROLE:-primary}"
ESCALATE_SECONDS="${PROBE_ESCALATE:-1800}"
WEBHOOK_FILE="${WEBHOOK_FILE:-/etc/agentforge/feishu-webhook}"
CURL_TIMEOUT="${PROBE_TIMEOUT:-3}"

CHECKS_DIR="$STATE_DIR/checks"
ACTIVE_FILE="$STATE_DIR/active"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
mkdir -p "$CHECKS_DIR"

INSTANCE="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["instance"])' "$SERVICES_FILE")"
HUB_URL="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("hub_ready_url",""))' "$SERVICES_FILE")"

say() { ((VERBOSE)) && printf '%s\n' "$*"; return 0; }

# ---- 通知：支持 feishu / telegram / generic，按 NOTIFY_KIND 切换
#
# 为什么做成可切换：飞书的自定义机器人入口受企业管理员控制，Telegram 没有这个限制。
# 两者的差别只是 POST 的 JSON 结构，抽出来以后换渠道不用改脚本。
NOTIFY_KIND="${NOTIFY_KIND:-feishu}"
NOTIFY_CONF="${NOTIFY_CONF:-/etc/agentforge/notify.conf}"
# shellcheck disable=SC1090
[[ -r "$NOTIFY_CONF" ]] && { set -a; . "$NOTIFY_CONF"; set +a; }

notify() {
  local text="$1"

  case "$NOTIFY_KIND" in
    feishu)
      [[ -r "$WEBHOOK_FILE" ]] || { echo "跳过通知：读不到 $WEBHOOK_FILE" >&2; return 0; }
      local hook
      hook="$(tr -d '\r\n' < "$WEBHOOK_FILE")"
      [[ -n "$hook" ]] || return 0
      local payload
      payload="$(printf '%s' "$text" | python3 -c '
import json,sys
print(json.dumps({"msg_type":"text","content":{"text":sys.stdin.read()}}, ensure_ascii=False))
')"
      curl -fsS -m 10 -X POST "$hook" -H 'Content-Type: application/json' -d "$payload" >/dev/null \
        || echo "飞书通知发送失败" >&2
      ;;

    telegram)
      : "${TELEGRAM_TOKEN:?TELEGRAM_TOKEN 未配置}"
      : "${TELEGRAM_CHAT_ID:?TELEGRAM_CHAT_ID 未配置}"
      local payload
      payload="$(printf '%s' "$text" | python3 -c '
import json,os,sys
print(json.dumps({"chat_id": os.environ["TELEGRAM_CHAT_ID"], "text": sys.stdin.read(),
                  "disable_web_page_preview": True}, ensure_ascii=False))
')"
      curl -fsS -m 10 -X POST "https://api.telegram.org/bot${TELEGRAM_TOKEN}/sendMessage" \
        -H 'Content-Type: application/json' -d "$payload" >/dev/null \
        || echo "Telegram 通知发送失败" >&2
      ;;

    generic)
      [[ -r "$WEBHOOK_FILE" ]] || { echo "跳过通知：读不到 $WEBHOOK_FILE" >&2; return 0; }
      local hook
      hook="$(tr -d '\r\n' < "$WEBHOOK_FILE")"
      [[ -n "$hook" ]] || return 0
      local payload
      payload="$(printf '%s' "$text" | python3 -c '
import json,sys
print(json.dumps({"text": sys.stdin.read()}, ensure_ascii=False))
')"
      curl -fsS -m 10 -X POST "$hook" -H 'Content-Type: application/json' -d "$payload" >/dev/null \
        || echo "通用 webhook 发送失败" >&2
      ;;

    *)
      echo "未知 NOTIFY_KIND=$NOTIFY_KIND（可选 feishu / telegram / generic）" >&2
      ;;
  esac
}
# 累计失败次数，输出到 $TMP/counts/<svc>.<check>
bump() {
  local key="$1" ok="$2"
  local file="$CHECKS_DIR/$key"
  local count=0
  [[ -f "$file" ]] && count="$(cat "$file")"
  if [[ "$ok" == "1" ]]; then
    count=0
  else
    count=$((count + 1))
  fi
  printf '%s' "$count" > "$file"
  printf '%s\n' "$count"
}

# ---- 单服务检查（在子 shell 里跑，结果写文件）
check_service() {
  local name="$1" mgmt="$2" public="$3" checks="$4"
  local out="$TMP/r.$name"

  IFS=',' read -ra list <<< "$checks"
  for check in "${list[@]}"; do
    case "$check" in
      readyz)
        code="$(curl -s -o /dev/null -m "$CURL_TIMEOUT" -w '%{http_code}' "http://$mgmt/readyz" 2>/dev/null || echo 000)"
        ok=0; [[ "$code" == "200" ]] && ok=1
        c="$(bump "$name.readyz" "$ok")"
        printf '%s\t%s\t%s\t%s\n' "$name" readyz "$ok" "HTTP $code (count=$c)" >> "$out"
        ;;
      business)
        token="$(curl -s -m "$CURL_TIMEOUT" -X POST "$public/api/v1/auth/login" \
          -H 'Content-Type: application/json' \
          -d "{\"email\":\"$PROBE_EMAIL\",\"password\":\"$PROBE_PASSWORD\"}" 2>/dev/null \
          | python3 -c 'import json,sys
try: print(json.load(sys.stdin).get("token",""))
except Exception: print("")' 2>/dev/null || true)"
        if [[ -n "$token" ]]; then
          me="$(curl -s -o /dev/null -m "$CURL_TIMEOUT" -w '%{http_code}' \
            -H "Authorization: Bearer $token" "$public/api/v1/users/me" 2>/dev/null || echo 000)"
          ok=0; [[ "$me" == "200" ]] && ok=1
          c="$(bump "$name.business" "$ok")"
          printf '%s\t%s\t%s\t%s\n' "$name" business "$ok" "login ok, me HTTP $me (count=$c)" >> "$out"
        else
          c="$(bump "$name.business" 0)"
          printf '%s\t%s\t%s\t%s\n' "$name" business 0 "登录失败 (count=$c)" >> "$out"
        fi
        ;;
      healthz)
        code="$(curl -s -o /dev/null -m "$CURL_TIMEOUT" -w '%{http_code}' "http://$mgmt/healthz" 2>/dev/null || echo 000)"
        ok=0; [[ "$code" == "200" ]] && ok=1
        c="$(bump "$name.healthz" "$ok")"
        printf '%s\t%s\t%s\t%s\n' "$name" healthz "$ok" "HTTP $code (count=$c)" >> "$out"
        ;;
    esac
  done
}

# ---- 自检用：清单里应该产出多少行结果
EXPECTED="$(python3 -c '
import json,sys
d=json.load(open(sys.argv[1]))
print(sum(len(s["checks"]) for s in d["services"]))
' "$SERVICES_FILE")"
if [[ "$ROLE" == "primary" && -n "$HUB_URL" ]]; then
  EXPECTED=$((EXPECTED + 1))
fi

# ---- 读取清单并并行检查
# 分隔符必须用非空白字符：tab 属于 IFS 空白，空字段会被合并，
# 导致 "ws | 127.0.0.1:18091 | (空) | readyz" 整体左移，
# ws 的 checks 变成空、一个检查都不跑（且不报错）。
while IFS='|' read -r name mgmt public checks; do
  [[ -n "$name" ]] || continue
  check_service "$name" "$mgmt" "$public" "$checks" &
done < <(python3 -c '
import json,sys
d=json.load(open(sys.argv[1]))
for s in d["services"]:
    print("|".join([s["name"], s["mgmt"], s.get("public",""), ",".join(s["checks"])]))
' "$SERVICES_FILE")

# hub 可达性：共享检查，只由 primary 上报
if [[ "$ROLE" == "primary" && -n "$HUB_URL" ]]; then
  (
    code="$(curl -s -o /dev/null -m "$CURL_TIMEOUT" -w '%{http_code}' "$HUB_URL" 2>/dev/null || echo 000)"
    ok=0; [[ "$code" == "200" ]] && ok=1
    c="$(bump "hub.hub" "$ok")"
    printf '%s\t%s\t%s\t%s\n' "hub" hub "$ok" "HTTP $code (count=$c)" >> "$TMP/r.hub"
  ) &
fi
wait

# ---- 自检：实际产出的结果行数必须等于期望
# 少了说明某个服务/检查项在运行中被跳过（例如解析丢字段、子 shell 异常），
# 这类问题不会抛错，只会让"少检查了"看起来像"一切正常"。
ACTUAL="$(cat "$TMP"/r.* 2>/dev/null | grep -c . || true)"
SELFTEST_FAIL=0
if [[ "$ACTUAL" != "$EXPECTED" ]]; then
  SELFTEST_FAIL=1
  notify "[SELFTEST] 检查项数量不符
host=${INSTANCE}
expected=${EXPECTED} actual=${ACTUAL}
说明有服务或检查项未执行，本轮的"全部正常"不可信。"
  echo "自检失败：期望 ${EXPECTED} 项，实际 ${ACTUAL} 项" >&2
fi

# ---- 汇总：按服务分组，达到阈值的才算失败
FAIL_LINES=""
FAIL_IDS=""
OK_IDS=""
while IFS=$'\t' read -r svc check ok detail; do
  [[ -n "$svc" ]] || continue
  say "  $svc/$check ok=$ok $detail"
  count="${detail##*count=}"; count="${count%%)*}"
  if [[ "$ok" == "0" ]] && [[ "${count:-0}" -ge "$THRESHOLD" ]]; then
    FAIL_LINES="${FAIL_LINES}  $svc.$check  $detail"$'\n'
    FAIL_IDS="${FAIL_IDS}${INSTANCE}:${svc}:${check}"$'\n'
  fi
done < <(cat "$TMP"/r.* 2>/dev/null | sort)

# ---- 与上次的 active 集合对比
touch "$ACTIVE_FILE"
prev_ids="$(cut -d'|' -f1 "$ACTIVE_FILE" 2>/dev/null | sort -u)"
now_ids="$(printf '%s' "$FAIL_IDS" | sed '/^$/d' | sort -u)"
now_epoch="$(date +%s)"

new_ids="$(comm -13 <(printf '%s\n' "$prev_ids") <(printf '%s\n' "$now_ids") | sed '/^$/d')"
gone_ids="$(comm -23 <(printf '%s\n' "$prev_ids") <(printf '%s\n' "$now_ids") | sed '/^$/d')"

# 更新 active：保留仍在失败的（沿用原 since），加入新失败的
{
  printf '%s\n' "$now_ids" | while read -r id; do
    [[ -n "$id" ]] || continue
    since="$(awk -F'|' -v i="$id" '$1==i{print $2; exit}' "$ACTIVE_FILE")"
    [[ -n "$since" ]] || since="$now_epoch"
    printf '%s|%s\n' "$id" "$since"
  done
} > "$ACTIVE_FILE.new"
mv "$ACTIVE_FILE.new" "$ACTIVE_FILE"

if [[ -n "$new_ids" ]]; then
  detail_for_id() {
    local id="$1" svc check
    svc="$(cut -d: -f2 <<< "$id")"
    check="$(cut -d: -f3 <<< "$id")"
    grep -E "^  ${svc}\.${check}  " <<< "$FAIL_LINES" || true
  }
  body=""
  while read -r id; do
    [[ -n "$id" ]] || continue
    body="${body}${id}"$'\n'"$(detail_for_id "$id")"$'\n'
  done <<< "$new_ids"

  notify "[INCIDENT] ${new_ids//$'\n'/, }
host=${INSTANCE} role=${ROLE}
first_seen=$(date -u +%Y-%m-%dT%H:%M:%SZ)

${body}
排查入口：hub 的 Grafana 日志面板按 instance/app 过滤；hub 自身不可达时直接登录主机。"
fi

if [[ -n "$gone_ids" ]]; then
  notify "[RESOLVED] ${gone_ids//$'\n'/, }
host=${INSTANCE}
resolved_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
fi

# 仍失败但没有新事件时，只在超过升级间隔提醒一次
if [[ -z "$new_ids" && -n "$now_ids" ]]; then
  while IFS='|' read -r id since; do
    [[ -n "$id" ]] || continue
    if (( now_epoch - since >= ESCALATE_SECONDS )); then
      notify "[STILL OPEN] id=${id}
host=${INSTANCE}
持续 $(( (now_epoch - since) / 60 )) 分钟仍未恢复"
      sed -i "s|^${id}|${id}|" "$ACTIVE_FILE" 2>/dev/null || true
    fi
  done < "$ACTIVE_FILE"
fi

(( SELFTEST_FAIL == 1 )) && exit 3
[[ -n "$now_ids" ]] && exit 1
say "全部正常"
exit 0
