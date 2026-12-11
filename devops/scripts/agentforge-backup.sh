#!/usr/bin/env bash
# agentforge-backup —— Restic 备份，按作业拆分
#
# 用法：
#   agentforge-backup config    配置文件（每天）
#   agentforge-backup mysql     数据库 dump（每天）
#   agentforge-backup volumes   监控数据卷（每周）
#   agentforge-backup verify    restic check（每周）
#   agentforge-backup prune     按 tag 删旧 + 清理（每周，必须串行）
#
# 为什么一个脚本多个入口：四个作业共享同一套凭据、通知和错误处理，
# 拆成四个脚本会各自演化、各自漏掉一处修正。
#
# 前置：
#   /etc/restic/env        仓库地址与凭据（600）
#   /etc/restic/password   仓库密码（600，必须另有离线副本）
#   /etc/agentforge/notify.conf  告警通道（可选；缺失时只记日志）
#
# 失败时发通知并返回非 0。**只有失败才通知**——每天的"成功"不打扰人。
set -uo pipefail

RESTIC_ENV="${RESTIC_ENV:-/etc/restic/env}"
JOB="${1:-}"

log() { printf '%s %s\n' "$(date '+%F %T')" "$*"; }
die() {
  local msg="$1"
  log "错误：$msg" >&2
  notify_backup "备份失败：${JOB:-unknown} @ $(hostname)" "$msg"
  exit 1
}

# ---- 通知（feishu / telegram / generic，与探针同一套约定）
NOTIFY_KIND="${NOTIFY_KIND:-telegram}"
NOTIFY_CONF="${NOTIFY_CONF:-/etc/agentforge/notify.conf}"
WEBHOOK_FILE="${WEBHOOK_FILE:-/etc/agentforge/feishu-webhook}"
# shellcheck disable=SC1090
[[ -r "$NOTIFY_CONF" ]] && { set -a; . "$NOTIFY_CONF"; set +a; }

notify_backup() {
  local title="$1" body="$2" text payload
  text="${title}
主机：$(hostname)
时间：$(date '+%F %T %Z')
${body}"

  case "$NOTIFY_KIND" in
    telegram)
      [[ -n "${TELEGRAM_TOKEN:-}" && -n "${TELEGRAM_CHAT_ID:-}" ]] || return 0
      payload="$(printf '%s' "$text" | python3 -c '
import json,os,sys
print(json.dumps({"chat_id":os.environ["TELEGRAM_CHAT_ID"],"text":sys.stdin.read(),
                  "disable_web_page_preview":True}, ensure_ascii=False))')"
      curl -fsS -m 10 -X POST "https://api.telegram.org/bot${TELEGRAM_TOKEN}/sendMessage" \
        -H 'Content-Type: application/json' -d "$payload" >/dev/null || true
      ;;
    feishu)
      [[ -r "$WEBHOOK_FILE" ]] || return 0
      payload="$(printf '%s' "$text" | python3 -c '
import json,sys
print(json.dumps({"msg_type":"text","content":{"text":sys.stdin.read()}}, ensure_ascii=False))')"
      curl -fsS -m 10 -X POST "$(tr -d '\r\n' < "$WEBHOOK_FILE")" \
        -H 'Content-Type: application/json' -d "$payload" >/dev/null || true
      ;;
    *)
      log "未配置通知通道（NOTIFY_KIND=$NOTIFY_KIND），仅记录日志"
      ;;
  esac
}

[[ -n "$JOB" ]] || die "缺少作业名（config / mysql / volumes / verify / prune）"
[[ -r "$RESTIC_ENV" ]] || die "读不到 $RESTIC_ENV"
[[ -r /etc/restic/password ]] || die "读不到 /etc/restic/password"

# shellcheck disable=SC1090
set -a; . "$RESTIC_ENV"; set +a
command -v restic >/dev/null || die "restic 未安装"

HOST_TAG="$(hostname -s)"

# systemd 的系统服务不设 HOME，cron 也可能没有；而 restic 需要缓存目录。
# 不兜底会报 "unable to locate cache directory: neither $XDG_CACHE_HOME nor $HOME are defined"。
if [[ -z "${RESTIC_CACHE_DIR:-}" && -z "${HOME:-}" ]]; then
  export RESTIC_CACHE_DIR=/var/cache/restic
  mkdir -p "$RESTIC_CACHE_DIR" 2>/dev/null || true
fi

# ---- 备份一组路径，自动跳过不存在的
backup_paths() {
  local tag="$1"; shift
  local -a existing=()
  local p
  for p in "$@"; do
    if [[ -e "$p" ]]; then
      existing+=("$p")
    else
      log "跳过不存在的路径：$p"
    fi
  done
  ((${#existing[@]})) || { log "没有可备份的路径（tag=$tag）"; return 0; }

  log "备份 ${#existing[@]} 个路径，tag=$tag"
  restic backup "${existing[@]}" \
    --host "$HOST_TAG" --tag "$tag" --tag prod \
    --exclude-caches --exclude '*.tmp' --exclude '*.log' \
    || die "restic backup 失败（tag=$tag）"
}

case "$JOB" in
  config)
    # 应用机与基建机的路径不同，各自 env 里覆盖
    PATHS=(
      /etc/agentforge
      /etc/alloy
      /etc/systemd/system/agentforge-api.service
      /etc/systemd/system/agentforge-ws.service
      /etc/systemd/system/agentforge-probe.service
      /etc/systemd/system/agentforge-probe.timer
      /etc/systemd/system/agentforge-backup@.service
      /etc/restic/env
    )
    # shellcheck disable=SC1091
    [[ -r /etc/restic/paths.conf ]] && { set -a; . /etc/restic/paths.conf; set +a; }
    backup_paths config "${PATHS[@]}"
    ;;

  mysql)
    [[ -r /etc/restic/mysql.cnf ]] || die "读不到 /etc/restic/mysql.cnf（备份账号凭据）"
    # 支持多库：BACKUP_DBS 用空格分隔，例如 "clinic mistake_book"
    # 用 --databases 一次导出多个库，restore 时不用手工 CREATE DATABASE。
    # shellcheck disable=SC1091
    [[ -r /etc/restic/paths.conf ]] && { set -a; . /etc/restic/paths.conf; set +a; }
    DB_LIST="${BACKUP_DBS:-${BACKUP_DB:-agentforge}}"
    read -ra DBS <<< "$DB_LIST"
    (( ${#DBS[@]} )) || die "BACKUP_DBS 为空"
    LOG_NAME="$(printf '%s+' "${DBS[@]}")"; LOG_NAME="${LOG_NAME%+}"
    log "dump 数据库：${DBS[*]}"

    # --set-gtid-purged 是 MySQL 专有选项，MariaDB 的 mysqldump 会直接报
    # "unknown variable 'set-gtid-purged=OFF'"。只有在源库开了 GTID
    # 且要恢复到没开 GTID 的实例时才需要，所以做成可选项：
    #   EXTRA_DUMP_OPTS=(--set-gtid-purged=OFF)
    EXTRA_DUMP_OPTS=()
    [[ -n "${GTID_PURGED_OFF:-}" ]] && EXTRA_DUMP_OPTS=(--set-gtid-purged=OFF)
    if (( ${#EXTRA_DUMP_OPTS[@]} )); then
      log "附加 dump 选项：${EXTRA_DUMP_OPTS[*]}"
    fi

    # --stdin-from-command：让 restic 记录 mysqldump 的退出码。
    # 普通管道在 mysqldump 失败时会生成"成功但内容为空"的快照。
    restic backup --stdin --stdin-filename "mysql/${HOST_TAG}/${LOG_NAME}.sql" \
      --host "$HOST_TAG" --tag mysql --tag prod \
      --stdin-from-command -- \
      mysqldump --defaults-extra-file=/etc/restic/mysql.cnf \
        --single-transaction --quick --routines --events --triggers \
        --no-tablespaces --default-character-set=utf8mb4 \
        "${EXTRA_DUMP_OPTS[@]}" \
        --databases "${DBS[@]}" \
      || die "mysqldump 或 restic backup 失败（数据库 ${DBS[*]}）"
    ;;

  volumes)
    # Grafana / Kuma 用 SQLite，运行中直接拷可能拷到写了一半的文件。
    # 每周停几秒比冒"恢复出来是坏库"的风险划算。
    COMPOSE_DIR="${COMPOSE_DIR:-/opt/agentforge-src/devops/docker/infra}"
    KUMA_DIR="${KUMA_DIR:-/opt/agentforge-src/devops/uptime-kuma}"
    log "停止 Grafana 与 Kuma 以便取得一致的 SQLite 快照"
    (cd "$COMPOSE_DIR" && docker compose stop grafana) || die "停止 grafana 失败"
    (cd "$KUMA_DIR" && docker compose stop) || die "停止 uptime-kuma 失败"

    status=0
    for vol in agentforge-obs_grafana-data agentforge-uptime_kuma-data; do
      if ! docker volume inspect "$vol" >/dev/null 2>&1; then
        log "跳过不存在的卷：$vol"
        continue
      fi
      log "备份卷 $vol"
      restic backup --stdin --stdin-filename "volumes/${vol}.tar" \
        --host "$HOST_TAG" --tag volumes --tag prod \
        --stdin-from-command -- \
        docker run --rm -v "${vol}:/data:ro" alpine tar -cf - -C /data . \
        || { log "卷 $vol 备份失败"; status=1; }
    done

    (cd "$COMPOSE_DIR" && docker compose start grafana) || log "启动 grafana 失败，请手工检查"
    (cd "$KUMA_DIR" && docker compose start) || log "启动 uptime-kuma 失败，请手工检查"
    (( status == 0 )) || die "有卷备份失败"
    ;;

  verify)
    log "restic check（读取 10% 数据校验哈希）"
    restic check --read-data-subset=10% || die "restic check 失败，仓库可能损坏"
    ;;

  prune)
    # 必须串行：prune 会锁仓库，多个作业同时跑会冲突
    log "按 tag 删除旧快照"
    restic forget --tag config --keep-daily 14 --keep-weekly 8 --keep-monthly 6 --prune \
      || die "config 保留策略失败"
    restic forget --tag mysql --keep-daily 7 --keep-weekly 4 --keep-monthly 3 --prune \
      || die "mysql 保留策略失败"
    restic forget --tag volumes --keep-weekly 8 --keep-monthly 6 --prune \
      || die "volumes 保留策略失败"
    ;;

  *)
    die "未知作业：$JOB"
    ;;
esac

log "完成：$JOB"
exit 0
