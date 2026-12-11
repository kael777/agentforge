#!/usr/bin/env bash
# pipewright-precheck —— 部署前的状态自查
#
# 装完之后，很多问题是"静默失败"的：服务在跑但读不到 master key、脚本节点 0 秒
# 失败但没有日志、部署报 Permission denied。它们都不是配置语法错误，而是**环境
# 少了一步**。这个脚本把那些"少了一步"逐条变成 PASS/FAIL。
#
# 用法：
#   sudo bash devops/scripts/pipewright-precheck.sh
#   sudo bash devops/scripts/pipewright-precheck.sh --target deploy@10.88.0.11
#
# 退出码：全部通过为 0，否则为 1。

set -uo pipefail

SERVICE="pipewright"
SVC_USER="pipewright"
ENV_FILE="/etc/pipewright/pipewright.env"
MASTER_KEY="/etc/pipewright/master.key"
DATA_DIR="/var/lib/pipewright"
DEPLOY_USER="deploy"
APP_ROOT="/opt/app"
TARGET=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    --target) TARGET="${2:?--target 需要 user@host}"; shift 2 ;;
    --app-root) APP_ROOT="${2:?--app-root 需要路径}"; shift 2 ;;
    -h|--help) sed -n '2,14p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "未知参数：$1" >&2; exit 2 ;;
  esac
done

FAIL=0
pass() { printf '  \033[32mPASS\033[0m  %s\n' "$*"; }
fail() { printf '  \033[31mFAIL\033[0m  %s\n' "$*"; FAIL=1; }
warn() { printf '  \033[33mWARN\033[0m  %s\n' "$*"; }

[[ "$(id -u)" -eq 0 ]] || { echo "需要 root 运行" >&2; exit 2; }

echo "== 1. 安装与服务"
if [[ -x /usr/local/bin/pipewright ]]; then
  pass "二进制存在：$(/usr/local/bin/pipewright --version 2>/dev/null || echo '版本未知')"
else
  fail "找不到 /usr/local/bin/pipewright"
fi

if systemctl is-active --quiet "$SERVICE"; then
  pass "服务 $SERVICE 运行中"
else
  fail "服务 $SERVICE 未运行（systemctl status $SERVICE）"
fi

RUN_USER="$(systemctl show "$SERVICE" -p User --value 2>/dev/null)"
if [[ "$RUN_USER" == "$SVC_USER" ]]; then
  pass "服务以专用用户运行：$RUN_USER"
elif [[ -z "$RUN_USER" || "$RUN_USER" == "root" ]]; then
  fail "服务以 root 运行——平台持有部署私钥，不应以 root 运行"
else
  warn "服务运行用户是 $RUN_USER（预期 $SVC_USER）"
fi

if ss -tlnp 2>/dev/null | grep -q '127\.0\.0\.1:8080'; then
  pass "监听在 127.0.0.1:8080"
elif ss -tlnp 2>/dev/null | grep -qE '(\*|0\.0\.0\.0):8080'; then
  fail "监听在所有网卡（*:8080）——应对公网关闭"
else
  fail "没有监听 8080"
fi

echo "== 2. 密钥与配置"
if [[ -f "$MASTER_KEY" ]]; then
  OWNER="$(stat -c '%U' "$MASTER_KEY")"
  PERM="$(stat -c '%a' "$MASTER_KEY")"
  if [[ "$OWNER" == "$SVC_USER" && "$PERM" == "400" ]]; then
    pass "master.key 属主/权限正确（$OWNER $PERM）"
  elif [[ "$PERM" =~ ^40[04]$ ]]; then
    warn "master.key 是 $OWNER $PERM；若属主不是 $SVC_USER，组可读需要 440"
  else
    fail "master.key 权限是 $PERM，应为 400（属主 $SVC_USER）"
  fi
  if sudo -u "$SVC_USER" test -r "$MASTER_KEY"; then
    pass "$SVC_USER 能读 master.key"
  else
    fail "$SVC_USER 读不到 master.key —— 界面会提示“保险库未配置 master key”"
  fi
else
  fail "缺少 $MASTER_KEY"
fi

if [[ -f "$ENV_FILE" ]]; then
  if grep -q '^PIPEWRIGHT_ADDR=127\.0\.0\.1' "$ENV_FILE"; then
    pass "PIPEWRIGHT_ADDR 指向回环"
  else
    fail "PIPEWRIGHT_ADDR 未指向 127.0.0.1（$(grep '^PIPEWRIGHT_ADDR=' "$ENV_FILE" || echo '未设置')）"
  fi
  if grep -q '^PIPEWRIGHT_ADMIN_PASSWORD=.' "$ENV_FILE"; then
    pass "已配置管理员密码"
  else
    warn "未配置管理员密码——首次初始化后无法用密码登录"
  fi
else
  fail "缺少 $ENV_FILE"
fi

echo "== 3. Docker（script 节点需要）"
if command -v docker >/dev/null 2>&1; then
  if sudo -u "$SVC_USER" docker info >/dev/null 2>&1; then
    pass "$SVC_USER 可以访问 Docker"
  else
    fail "$SVC_USER 无 Docker 权限（usermod -aG docker $SVC_USER 后重启服务）"
  fi
else
  warn "未安装 Docker；script 节点与隔离构建不可用（SSH 部署与通知不受影响）"
fi

echo "== 4. 部署用户与密钥"
if id "$DEPLOY_USER" >/dev/null 2>&1; then
  pass "部署用户存在：$DEPLOY_USER"
else
  fail "部署用户 $DEPLOY_USER 不存在"
fi

AK="/home/$DEPLOY_USER/.ssh/authorized_keys"
if [[ -f "$AK" ]]; then
  AK_PERM="$(stat -c '%a' "$AK")"
  [[ "$AK_PERM" == "600" ]] && pass "authorized_keys 权限 600" || fail "authorized_keys 权限是 $AK_PERM，应为 600"
  [[ "$(stat -c '%U' "$AK")" == "$DEPLOY_USER" ]] && pass "authorized_keys 属主正确" || fail "authorized_keys 属主不是 $DEPLOY_USER"
else
  fail "缺少 $AK"
fi

SSH_DIR="/var/lib/$SERVICE/.ssh"
PRIV="$SSH_DIR/id_ed25519"
if [[ -f "$PRIV" ]]; then
  PRIV_PERM="$(stat -c '%a' "$PRIV")"
  [[ "$PRIV_PERM" == "600" ]] && pass "部署私钥权限 600" || fail "部署私钥权限是 $PRIV_PERM，应为 600"
  [[ "$(stat -c '%U' "$PRIV")" == "$SVC_USER" ]] && pass "部署私钥属主是 $SVC_USER" || fail "部署私钥属主不是 $SVC_USER"
else
  fail "缺少 $PRIV"
fi

KH="$SSH_DIR/known_hosts"
if [[ -f "$KH" ]]; then
  KH_PERM="$(stat -c '%a' "$KH")"
  [[ "$KH_PERM" == "600" ]] && pass "known_hosts 权限 600" || fail "known_hosts 权限是 $KH_PERM，应为 600"
  LOCAL_FP="$(ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub 2>/dev/null | awk '{print $2}')"
  if [[ -n "$LOCAL_FP" ]] && ssh-keygen -lf "$KH" 2>/dev/null | grep -q "${LOCAL_FP}"; then
    pass "known_hosts 含本机 ED25519 指纹"
  else
    warn "known_hosts 里没有本机 ED25519 指纹（接远程目标时这是正常的）"
  fi
else
  fail "缺少 $KH —— 平台会拒绝连接未知主机"
fi

echo "== 5. 部署路径"
if [[ -d "$APP_ROOT" ]]; then
  pass "部署根目录存在：$APP_ROOT"
  if sudo -u "$DEPLOY_USER" test -w "$APP_ROOT"; then
    pass "$DEPLOY_USER 对 $APP_ROOT 可写"
  else
    fail "$DEPLOY_USER 对 $APP_ROOT 不可写（install -d -o $DEPLOY_USER -g $DEPLOY_USER $APP_ROOT）"
  fi
else
  fail "部署根目录不存在：$APP_ROOT（deploy_ssh 不会创建父目录）"
fi

echo "== 6. 端到端 SSH"
TARGETS=()
[[ -n "$TARGET" ]] && TARGETS+=("$TARGET")
# 自环场景：同时测本机
TARGETS+=("$DEPLOY_USER@127.0.0.1")

for t in "${TARGETS[@]}"; do
  if sudo -u "$SVC_USER" ssh -i "$PRIV" -o BatchMode=yes -o ConnectTimeout=5 "$t" 'echo ok' >/dev/null 2>&1; then
    pass "$SVC_USER 可以 SSH 到 $t"
  else
    fail "$SVC_USER 无法 SSH 到 $t（密钥 / known_hosts / 权限）"
  fi
done

echo
if [[ "$FAIL" -eq 0 ]]; then
  echo "全部通过。"
else
  echo "存在失败项，按上面提示逐条处理。"
fi
exit "$FAIL"
