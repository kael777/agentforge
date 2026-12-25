#!/usr/bin/env bash
# agentforge-bootstrap —— 新机器的一次性初始化
#
# 解决的问题：每加一台机器都要手工抄 unit、装固定版本的二进制、建目录、启定时器。
# 抄漏了不会报错，只会在几周后表现为"这台没有备份"或"这台没有监控"。
#
# ============================================================================
# 它做什么（严格按这个顺序执行）
# ============================================================================
#
#   0. 前置检查
#      - 确认以 root 执行（--dry-run 除外）
#      - 确认 $SOURCE/devops 存在（仓库路径，默认 /opt/agentforge-src）
#      - 确认 unit 模板与备份脚本都在仓库里
#      - 确认有 systemd
#
#   1. 安装 restic（固定版本，默认 0.20.0）
#      - 已是目标版本 → 跳过
#      - 否则从 GitHub 下载 .bz2 + SHA256SUMS，校验后装到 /usr/local/bin
#      - 若系统里有 apt 版 restic，移除它：两个版本共存时"哪个生效"取决于
#        PATH 与 shell 缓存，systemd 和交互 shell 可能用不同的那个
#
#   2. 建目录
#      /etc/restic              700  凭据与配置
#      /var/cache/restic        755  restic 缓存（systemd 服务没有 HOME）
#      /var/lib/agentforge-backup 755  运行状态
#
#   3. 装备份脚本
#      /usr/local/sbin/agentforge-backup  ← devops/scripts/agentforge-backup.sh
#
#   4. 装 systemd unit（覆盖写，仓库是唯一真相）
#      agentforge-backup@.service        模板服务
#      agentforge-backup-config.timer    每天 03:10
#      agentforge-backup-mysql.timer     每天 03:20
#      agentforge-backup-volumes.timer   每周日 03:30
#      agentforge-backup-verify.timer    每周日 05:00
#      agentforge-backup-prune.timer     每周日 05:30
#      agentforge-backup-freshness.timer 每小时第 45 分钟（仅 hub 显式启用）
#
#   5. 按角色启用 timer
#      --role app : config，若加 --with-mysql 再加 mysql
#      --role hub : config + volumes + verify + prune
#                  （prune 会锁仓库，只应在一台机器上跑）
#
#   6. 可选：安装 Alloy（--with-alloy）
#      - 装 /usr/local/bin/alloy
#      - 建 alloy 用户与目录
#      - 装 /etc/alloy/config.alloy 与 alloy.service
#      - 把 alloy 加入 systemd-journal 组（否则日志一条都采不到且不报错）
#
#   6.5 可选：安装取证工具（--with-incident）
#      装 /usr/local/sbin/agentforge-incident 与 /var/lib/agentforge-incident
#
#   6.6 可选：安装告警入口（--with-gateway）
#      装常驻小服务 agentforge-gateway（监听 10.88.0.1:8088），
#      首次安装生成 gateway.conf（含 token）与 incidents.map，
#      健康检查通过后打印要粘进 Kuma 的 Webhook URL
#
#   7. 清点缺失项
#      检查 /etc/restic/env、/etc/restic/password、mysql.cnf、notify.conf 是否存在，
#      不生成它们（涉及凭据），只把它们列出来
#
#   8. 自检并打印下一步
#      - restic 版本、是否支持 --stdin-from-command
#      - 各 timer 是否已加载
#      - alloy 是否装好、是否在 journal 组
#      - 最后列出"必须人工填的凭据文件"清单
#
# ============================================================================
# 它不做什么
# ============================================================================
#
#   - 不写 /etc/restic/env、/etc/restic/password（仓库地址、S3 凭据、仓库密码）
#   - 不建 MySQL 备份账号、不写 /etc/restic/mysql.cnf
#   - 不配 /etc/agentforge/notify.conf（Telegram token）
#   - 不写 /etc/agentforge/alloy.env、/etc/agentforge/obs.password
#   - 不写 /etc/agentforge/obs-readonly（只读查询凭据，需要 htpasswd-readonly 那一对）
#   - 不动 /etc/restic/paths.conf（每台机器的库名、路径不同）
#
#   这些都需要人的判断或从密码管理器取值。脚本只负责把清单打出来，
#   以及在自检里标出"还缺哪几个"。
#
# ============================================================================
# 幂等性
# ============================================================================
#
#   可以重复执行，不会破坏已完成的配置：
#     - restic 版本已是目标值 → 跳过下载
#     - unit 文件 → 覆盖写（仓库为准）
#     - timer → enable --now 本身幂等
#     - alloy 已在 journal 组 → 跳过 usermod
#
#   但**不会**覆盖已有凭据文件——那些只检测存在性，不改内容。
#
# ============================================================================
# 用法
# ============================================================================
#
#   agentforge-bootstrap --role hub
#   agentforge-bootstrap --role app --with-mysql
#   agentforge-bootstrap --role app --instance app-b --with-mysql --with-alloy
#   agentforge-bootstrap --role app --dry-run      # 只打印，不改动（不需要 root）
#
# 退出码：0 成功；1 执行失败；2 参数错误
#
set -uo pipefail

ROLE=""
INSTANCE=""
SOURCE="${AGENTFORGE_SOURCE:-/opt/agentforge-src}"
REPO_URL="${AGENTFORGE_REPO:-https://github.com/kael777/agentforge.git}"
RESTIC_VERSION="${RESTIC_VERSION:-0.20.0}"
WITH_MYSQL=0
WITH_FRESHNESS=0
WITH_ALLOY=0
WITH_INCIDENT=0
WITH_GATEWAY=0
GATEWAY_APP="agentforge-api"
ALLOW_DOCKER_UFW=0
UPDATE=0
DRY_RUN=0

usage() {
  cat <<'EOF'
用法：agentforge-bootstrap --role app|hub [选项]

  --role app|hub       必填。app=应用机（config + 可选 mysql），hub=基建机（config + volumes + verify + prune）
  --instance NAME      写进 alloy.env 的实例名，例如 app-a
  --source DIR         仓库路径，默认 /opt/agentforge-src（不存在时自动 clone）
  --update             如果 --source 已是 git 仓库，先 git pull --ff-only
  --restic-version V   默认 0.20.0
  --with-mysql         启用 mysql 备份作业（应用机）
  --with-freshness     hub 每小时检查备份时效，需要 /etc/agentforge/backup-policy.json
  --with-alloy         安装并配置 Grafana Alloy
  --with-incident      安装只读取证工具（agentforge-incident）
  --with-gateway       安装 Kuma webhook 入口（常驻小服务，依赖 --with-incident）
  --gateway-app NAME   告警映射到的默认 app 标签，默认 agentforge-api
  --allow-docker-ufw   自动为 Docker 网段放行 gateway 端口（默认只提示）
  --dry-run            只打印将要做什么
  -h, --help
EOF
}

while (($#)); do
  case "$1" in
    --role) ROLE="${2:-}"; shift 2 ;;
    --instance) INSTANCE="${2:-}"; shift 2 ;;
    --source) SOURCE="${2:-}"; shift 2 ;;
    --update) UPDATE=1; shift ;;
    --restic-version) RESTIC_VERSION="${2:-}"; shift 2 ;;
    --with-mysql) WITH_MYSQL=1; shift ;;
    --with-freshness) WITH_FRESHNESS=1; shift ;;
    --with-alloy) WITH_ALLOY=1; shift ;;
    --with-incident) WITH_INCIDENT=1; shift ;;
    --with-gateway) WITH_GATEWAY=1; WITH_INCIDENT=1; shift ;;
    --gateway-app) GATEWAY_APP="${2:-}"; shift 2 ;;
    --allow-docker-ufw) ALLOW_DOCKER_UFW=1; shift ;;
    --dry-run) DRY_RUN=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "未知参数：$1" >&2; usage; exit 2 ;;
  esac
done

[[ -n "$ROLE" ]] || { echo "缺少 --role" >&2; usage; exit 2; }
[[ "$ROLE" == "app" || "$ROLE" == "hub" ]] || { echo "--role 只能是 app 或 hub" >&2; exit 2; }
if ((WITH_FRESHNESS)); then
  [[ "$ROLE" == hub ]] || { echo "--with-freshness 仅适用于 hub" >&2; exit 2; }
  if ((!DRY_RUN)) && [[ ! -s /etc/agentforge/backup-policy.json ]]; then
    echo "请参照 devops/backup-policy.example.json 配置 /etc/agentforge/backup-policy.json" >&2
    exit 2
  fi
fi

log()  { printf '[bootstrap] %s\n' "$*"; }
warn() { printf '[bootstrap] 警告：%s\n' "$*" >&2; }
die()  { printf '[bootstrap] 错误：%s\n' "$*" >&2; exit 1; }
run()  {
  if ((DRY_RUN)); then
    printf '[dry-run] %s\n' "$*"
  else
    "$@"
  fi
}

# dry-run 不需要 root：它不改任何东西，允许在开发机上预览
((DRY_RUN)) || ((EUID == 0)) || die "需要 root 执行（--dry-run 除外）"

MISSING=()   # 需要人工处理的项，最后统一打印
have() { [[ -e "$1" ]] || MISSING+=("$1"); }

# ---------------------------------------------------------------- 0. 前置检查
log "角色=$ROLE 机器=$(hostname -s) 仓库=$SOURCE"

# 自动准备仓库：新机器上不需要手工传任何文件
if [[ ! -d "$SOURCE/devops" ]]; then
  log "本地没有仓库，从 $REPO_URL 拉取到 $SOURCE"
  if ((DRY_RUN)); then
    log "[dry-run] git clone --depth 1 $REPO_URL $SOURCE"
  else
    command -v git >/dev/null || die "需要 git（apt install -y git）"
    mkdir -p "$(dirname "$SOURCE")"
    git clone --depth 1 "$REPO_URL" "$SOURCE" >/dev/null 2>&1 \
      || die "clone 失败：$REPO_URL（私有仓库需要先配好凭据）"
    log "clone 完成"
  fi
elif ((UPDATE)) && [[ -d "$SOURCE/.git" ]]; then
  log "更新仓库：git pull --ff-only"
  ((DRY_RUN)) || git -C "$SOURCE" pull --ff-only >/dev/null 2>&1 || warn "git pull 失败，继续用本地版本"
fi

SOURCE_OK=0
[[ -d "$SOURCE/devops" ]] && SOURCE_OK=1
if (( ! SOURCE_OK )); then
  if ((DRY_RUN)); then
    warn "dry-run：仓库尚未就绪，后续只演示命令，不做存在性检查"
  else
    die "在 $SOURCE 找不到 devops/，用 --source 指定仓库路径"
  fi
fi
if (( SOURCE_OK )); then
  have "$SOURCE/devops/systemd/agentforge-backup@.service"
  have "$SOURCE/devops/scripts/agentforge-backup.sh"
  have "$SOURCE/devops/scripts/backup_status.py"
  (( ${#MISSING[@]} == 0 )) || die "仓库文件不完整：${MISSING[*]}"
fi

command -v systemctl >/dev/null || die "没有 systemd，这个脚本不适用"

# ---------------------------------------------------------------- 1. restic
install_restic() {
  local want="$1" cur=""
  if command -v restic >/dev/null 2>&1; then
    cur="$(restic version 2>/dev/null | awk '{print $2}')"
  fi
  if [[ "$cur" == "$want" ]]; then
    log "restic 已是 $want，跳过"
    return 0
  fi
  log "安装 restic $want（当前：${cur:-无}）"
  ((DRY_RUN)) && { log "[dry-run] 下载并安装 restic $want"; return 0; }

  local tmp; tmp="$(mktemp -d)"
  (
    cd "$tmp" || exit 1
    curl -fsSLO "https://github.com/restic/restic/releases/download/v${want}/restic_${want}_linux_amd64.bz2" || exit 1
    curl -fsSLO "https://github.com/restic/restic/releases/download/v${want}/SHA256SUMS" || exit 1
    sha256sum -c SHA256SUMS --ignore-missing || exit 1
    bunzip2 -f "restic_${want}_linux_amd64.bz2" || exit 1
    install -m 755 "restic_${want}_linux_amd64" /usr/local/bin/restic || exit 1
  ) || { rm -rf "$tmp"; die "restic 安装失败"; }
  rm -rf "$tmp"

  # apt 版本留着会和新版共存，"哪个生效"取决于 PATH 与 shell 缓存
  if dpkg -l restic >/dev/null 2>&1; then
    log "移除 apt 版 restic，避免两个版本共存"
    apt-get remove -y restic >/dev/null 2>&1 || true
  fi
  hash -r 2>/dev/null || true
}
install_restic "$RESTIC_VERSION"

# ---------------------------------------------------------------- 2. 目录
log "创建目录与权限"
run install -d -m 700 /etc/restic
run install -d -m 755 /var/cache/restic
run install -d -m 755 /var/lib/agentforge-backup

# ---------------------------------------------------------------- 3. 脚本
log "安装备份脚本"
run install -m 755 "$SOURCE/devops/scripts/agentforge-backup.sh" /usr/local/sbin/agentforge-backup
run install -m 644 "$SOURCE/devops/scripts/backup_status.py" /usr/local/sbin/backup_status.py

# ---------------------------------------------------------------- 4. unit
log "安装 systemd unit"
for unit in agentforge-backup@.service \
            agentforge-backup-config.timer \
            agentforge-backup-mysql.timer \
            agentforge-backup-volumes.timer \
            agentforge-backup-freshness.timer \
            agentforge-backup-verify.timer \
            agentforge-backup-prune.timer; do
  [[ -f "$SOURCE/devops/systemd/$unit" ]] || { warn "缺 $unit，跳过"; continue; }
  run install -m 644 "$SOURCE/devops/systemd/$unit" "/etc/systemd/system/$unit"
done

# ---------------------------------------------------------------- 5. 按角色启用
TIMERS=()
case "$ROLE" in
  app)
    TIMERS+=(agentforge-backup-config.timer)
    ((WITH_MYSQL)) && TIMERS+=(agentforge-backup-mysql.timer)
    ;;
  hub)
    TIMERS+=(agentforge-backup-config.timer
             agentforge-backup-volumes.timer
             agentforge-backup-verify.timer
             agentforge-backup-prune.timer)
    ((WITH_FRESHNESS)) && TIMERS+=(agentforge-backup-freshness.timer)
    ;;
esac

run systemctl daemon-reload
for t in "${TIMERS[@]}"; do
  log "启用 $t"
  run systemctl enable --now "$t"
done

# ---------------------------------------------------------------- 6. Alloy（可选）
if ((WITH_ALLOY)); then
  [[ -n "$INSTANCE" ]] || die "--with-alloy 需要 --instance"
  log "安装 Alloy（版本由 releases/latest 决定，装完请记进 docs/inventory.md）"
  if ! command -v alloy >/dev/null 2>&1; then
    ((DRY_RUN)) || {
      tmp="$(mktemp -d)"
      ( cd "$tmp" \
        && curl -fsSLO https://github.com/grafana/alloy/releases/latest/download/alloy-linux-amd64.zip \
        && unzip -oq alloy-linux-amd64.zip \
        && install -m 755 alloy-linux-amd64 /usr/local/bin/alloy ) || die "Alloy 安装失败"
      rm -rf "$tmp"
    }
  fi
  run useradd --system --home /var/lib/alloy --shell /usr/sbin/nologin alloy
  run install -d -m 755 -o alloy -g alloy /var/lib/alloy
  run install -d -m 750 -o root -g alloy /etc/alloy
  run install -m 640 -o root -g alloy "$SOURCE/devops/alloy/config.alloy" /etc/alloy/config.alloy
  run install -m 644 "$SOURCE/devops/systemd/alloy.service" /etc/systemd/system/alloy.service

  # alloy 必须能读 journald，否则日志一条都采不到且不报错
  if ! id -nG alloy 2>/dev/null | grep -qw systemd-journal; then
    log "把 alloy 加入 systemd-journal 组（否则日志静默为空）"
    run usermod -aG systemd-journal alloy
  fi

  have /etc/agentforge/alloy.env
  have /etc/agentforge/obs.password
  if [[ ! -f /etc/alloy/targets/targets.json ]]; then
    run install -d -m 755 /etc/alloy/targets
    MISSING+=("/etc/alloy/targets/targets.json（用 render-observability.py 生成）")
  fi
  run systemctl daemon-reload
  run systemctl enable alloy.service
  ((DRY_RUN)) || systemctl restart alloy.service 2>/dev/null || warn "Alloy 启动失败，看 journalctl -u alloy"
fi

# ---------------------------------------------------------------- 6.5 取证工具
if ((WITH_INCIDENT)); then
  log "安装只读取证工具"
  run install -m 755 "$SOURCE/devops/scripts/agentforge-incident.py" /usr/local/sbin/agentforge-incident
  run install -d -m 755 /var/lib/agentforge-incident
  have /etc/agentforge/obs-readonly
  have /etc/agentforge/backup-policy.json
fi

# ---------------------------------------------------------------- 6.6 告警入口
if ((WITH_GATEWAY)); then
  log "安装告警入口（常驻小服务）"
  run install -m 755 "$SOURCE/devops/scripts/agentforge-gateway.py" /usr/local/sbin/agentforge-gateway
  run install -m 644 "$SOURCE/devops/systemd/agentforge-gateway.service" /etc/systemd/system/agentforge-gateway.service
  run install -d -m 755 /var/lib/agentforge-gateway

  if [[ -f /etc/agentforge/gateway.conf ]]; then
    log "复用已有 gateway.conf"
  elif ((DRY_RUN)); then
    log "[dry-run] 生成 token 并写 /etc/agentforge/gateway.conf"
  else
    GW_TOKEN="$(openssl rand -hex 16)"
    cat > /etc/agentforge/gateway.conf <<EOF
GATEWAY_TOKEN=${GW_TOKEN}
GATEWAY_BIND=10.88.0.1:8088
GATEWAY_COOLDOWN=1800
INCIDENT_MAP=/etc/agentforge/incidents.map
EOF
    chmod 600 /etc/agentforge/gateway.conf
    log "已生成 gateway.conf"
  fi

  if [[ ! -f /etc/agentforge/incidents.map ]]; then
    ((DRY_RUN)) || cat > /etc/agentforge/incidents.map <<EOF
# 监控项名称 = app 标签；空值表示只转发原文不取证
api 登录 = ${GATEWAY_APP}
api 存活 = ${GATEWAY_APP}
A 主机存活 =
EOF
    ((DRY_RUN)) && log "[dry-run] 会写 incidents.map" || log "已写 incidents.map（名称要与 Kuma 里的一字不差）"
  fi

  run systemctl daemon-reload
  run systemctl enable agentforge-gateway
  ((DRY_RUN)) || systemctl restart agentforge-gateway

  if ((DRY_RUN)); then
    log "[dry-run] 跳过健康检查"
  elif curl -fsS -m 3 http://10.88.0.1:8088/healthz >/dev/null 2>&1; then
    log "gateway 健康检查通过"
    GW_TOKEN_SHOW="$(sed -n 's/^GATEWAY_TOKEN=//p' /etc/agentforge/gateway.conf | head -1)"
    Kuma_WEBHOOK="http://10.88.0.1:8088/incident?token=${GW_TOKEN_SHOW}"
    log "Kuma 里新建 Webhook 通知，Post URL：${Kuma_WEBHOOK}"
  else
    warn "gateway 健康检查失败，看 journalctl -u agentforge-gateway -n 30"
  fi
fi
# ---------------------------------------------------------------- 7. 凭据检查
have /etc/restic/env
have /etc/restic/password
((WITH_MYSQL)) && have /etc/restic/mysql.cnf
[[ "$ROLE" == "hub" ]] && have /etc/restic/paths.conf
have /etc/agentforge/notify.conf

# ---------------------------------------------------------------- 7.5 告警入口的网络可达性
# Docker 容器访问宿主服务要过 ufw 的 INPUT 链。默认 deny 时网关端口不通，
# 表现为 Kuma 的 webhook 超时——这个坑不写进脚本就会每次都踩。
if ((WITH_GATEWAY)) && command -v ufw >/dev/null 2>&1; then
  if ufw status 2>/dev/null | head -1 | grep -q "active"; then
    if ufw status 2>/dev/null | grep -qE '^8088/tcp +ALLOW +172\.'; then
      log "ufw 已放行 Docker 网段到 8088"
    elif [[ "${ALLOW_DOCKER_UFW:-0}" == "1" ]]; then
      log "放行 Docker 网段到 8088"
      run ufw allow from 172.16.0.0/12 to any port 8088 proto tcp comment 'docker to gateway'
      run ufw reload
    else
      warn "ufw 是 active，但没有放行 Docker 网段到 8088。"
      warn "Kuma 在容器里，访问不到 gateway。执行："
      warn "  sudo ufw allow from 172.16.0.0/12 to any port 8088 proto tcp comment 'docker to gateway'"
      warn "  sudo ufw reload"
      warn "（或用 --allow-docker-ufw 让脚本自动加）"
    fi
  fi
fi
# ---------------------------------------------------------------- 8. 自检
echo
log "================ 自检 ================"

ok()   { printf '  [OK]   %s\n' "$*"; }
bad()  { printf '  [MISS] %s\n' "$*"; }

if command -v restic >/dev/null 2>&1; then
  v="$(restic version | awk '{print $2}')"
  [[ "$v" == "$RESTIC_VERSION" ]] && ok "restic $v（路径 $(command -v restic)）" \
                                  || bad "restic 版本 $v ≠ 期望 $RESTIC_VERSION"
  if restic backup --help 2>/dev/null | grep -q stdin-from-command; then
    ok "restic 支持 --stdin-from-command"
  else
    bad "restic 不支持 --stdin-from-command（版本过低）"
  fi
else
  bad "restic 未安装"
fi

for t in "${TIMERS[@]}"; do
  if systemctl list-timers --all 2>/dev/null | grep -q "$t"; then
    ok "定时器 $t 已加载"
  else
    bad "定时器 $t 未加载"
  fi
done

((WITH_ALLOY)) && {
  command -v alloy >/dev/null && ok "alloy $(alloy --version 2>/dev/null | head -1)" || bad "alloy 未安装"
  id -nG alloy 2>/dev/null | grep -qw systemd-journal && ok "alloy 在 systemd-journal 组" || bad "alloy 不在 systemd-journal 组"
}

echo
if (( ${#MISSING[@]} )); then
  log "还需要人工处理（$(( ${#MISSING[@]} )) 项）："
  printf '  - %s\n' "${MISSING[@]}"
else
  log "没有缺失项"
fi

cat <<'EOF'

下一步：填凭据（这些文件脚本不生成，因为需要从密码管理器取值）

  /etc/restic/env                 仓库地址与 S3 凭据
      export RESTIC_REPOSITORY="s3:https://<Account ID>.r2.cloudflarestorage.com/<桶名>"
      export RESTIC_PASSWORD_FILE=/etc/restic/password
      export AWS_ACCESS_KEY_ID="<Access Key ID>"
      export AWS_SECRET_ACCESS_KEY="<Secret Access Key>"
      export AWS_DEFAULT_REGION="auto"
      权限：chmod 600

  /etc/restic/password            仓库密码，必须与已有机器完全一致（scp 过来，别手抄）

  /etc/agentforge/notify.conf     通知渠道（gateway / incident / backup 共用）
      NOTIFY_KIND=telegram
      TELEGRAM_TOKEN=<BotFather 给的 token>
      TELEGRAM_CHAT_ID=<群或私聊的 chat id，群是负数>
      权限：chmod 600
      改完不用重启：发消息时现读

  /etc/agentforge/obs-readonly    只读查询账号（incident 用，不要复用写入密码）
      OBS_USER=readonly
      OBS_PASS=<与 htpasswd-readonly 里一致>
      LOKI_URL=http://10.88.0.1:3100
      PROM_URL=http://10.88.0.1:9091

  /etc/restic/mysql.cnf           仅应用机，MySQL 备份账号
      [client]
      user=backup
      password=<备份账号密码>
      host=localhost
      socket=/tmp/mysql.sock

验证顺序（手工能过不代表 systemd 能过，两个都要跑）：
  1. sudo agentforge-backup config
  2. sudo systemctl start agentforge-backup@config.service
  3. sudo agentforge-incident --app <app 标签> --no-notify
EOF

if ((WITH_GATEWAY)) && [[ -f /etc/agentforge/gateway.conf ]]; then
  cat <<EOF

Kuma 侧还要做的（界面操作，脚本代替不了）：
  设置 → 通知 → 新建 → 类型 Webhook
  Post URL：http://10.88.0.1:8088/incident?token=$(sed -n 's/^GATEWAY_TOKEN=//p' /etc/agentforge/gateway.conf | head -1)
  Content Type：application/json
  然后把「api 登录」「api 存活」「A 主机存活」三个监控项的通知都加上它
EOF
fi

log "完成"
