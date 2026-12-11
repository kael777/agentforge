#!/usr/bin/env python3
"""agentforge-gateway —— 告警入口：收 webhook → 去重 → 触发取证 → 推报告

为什么需要它：Uptime Kuma 的"Webhook"通知会把告警 POST 出去，但没人接。
这个小服务就是那个接的人。

设计约束：
  - **只读**：它不重启服务、不改配置、不删数据。取证脚本用只读账号查库。
  - **快速返回**：Kuma 有超时，收到请求先回 200，取证在后台线程跑。
  - **去重**：同一个监控项在冷却期内只触发一次，避免告警风暴时刷屏。
  - **鉴权**：URL 里带 token，且只绑 wg 地址——不对公网暴露。

配置：/etc/agentforge/gateway.conf
    GATEWAY_TOKEN=<随机串>
    GATEWAY_BIND=10.88.0.1:8088
    GATEWAY_COOLDOWN=1800          # 秒
    INCIDENT_MAP=/etc/agentforge/incidents.map

映射文件 /etc/agentforge/incidents.map（每行 "监控项名称 = app 标签"）：
    api 登录 = agentforge-api
    api 存活 = agentforge-api
    A 主机存活 =            # 空表示不取证，直接转发原始告警

用法：
    agentforge-gateway            # 前台运行（systemd 用这个）
    agentforge-gateway --once     # 只处理一次自检，用于排查
"""

from __future__ import annotations

import json
import os
import subprocess
import sys
import threading
import time
import urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

CONF = os.environ.get("GATEWAY_CONF", "/etc/agentforge/gateway.conf")
INCIDENT_BIN = os.environ.get("INCIDENT_BIN", "/usr/local/sbin/agentforge-incident")
STATE_DIR = Path(os.environ.get("GATEWAY_STATE", "/var/lib/agentforge-gateway"))
NOTIFY_CONF = os.environ.get("NOTIFY_CONF", "/etc/agentforge/notify.conf")


def load_conf(path: str) -> dict[str, str]:
    conf: dict[str, str] = {}
    try:
        with open(path, encoding="utf-8") as fh:
            for raw in fh:
                line = raw.strip()
                if not line or line.startswith("#") or "=" not in line:
                    continue
                k, _, v = line.partition("=")
                conf[k.strip()] = v.strip().strip("'\"")
    except OSError:
        pass
    return conf


def load_map(path: str) -> dict[str, str]:
    """监控项名称 → app 标签。空值表示"不取证"。"""
    mapping: dict[str, str] = {}
    try:
        with open(path, encoding="utf-8") as fh:
            for raw in fh:
                line = raw.strip()
                if not line or line.startswith("#") or "=" not in line:
                    continue
                name, _, app = line.partition("=")
                mapping[name.strip()] = app.strip()
    except OSError:
        pass
    return mapping


CONF_VALUES = load_conf(CONF)
TOKEN = CONF_VALUES.get("GATEWAY_TOKEN", "")
BIND = CONF_VALUES.get("GATEWAY_BIND", "10.88.0.1:8088")
COOLDOWN = int(CONF_VALUES.get("GATEWAY_COOLDOWN", "1800"))
MAP_FILE = CONF_VALUES.get("INCIDENT_MAP", "/etc/agentforge/incidents.map")


def log(msg: str) -> None:
    print(f"{time.strftime('%Y-%m-%d %H:%M:%S')} {msg}", flush=True)


def notify(text: str) -> None:
    conf = load_conf(NOTIFY_CONF)
    token = conf.get("TELEGRAM_TOKEN", "")
    chat = conf.get("TELEGRAM_CHAT_ID", "")
    if not token or not chat:
        log("未配置 Telegram，跳过转发")
        return
    import urllib.request

    payload = json.dumps(
        {"chat_id": chat, "text": text[:4000], "disable_web_page_preview": True},
        ensure_ascii=False,
    ).encode()
    req = urllib.request.Request(
        f"https://api.telegram.org/bot{token}/sendMessage",
        data=payload,
        headers={"Content-Type": "application/json"},
    )
    try:
        with urllib.request.urlopen(req, timeout=15) as resp:
            resp.read()
    except Exception as exc:  # noqa: BLE001 — 通知失败不能影响主流程
        log(f"通知发送失败：{exc}")


def dedup_ok(key: str) -> bool:
    """冷却期内相同 key 只处理一次。状态文件放本地，重启后仍然有效。"""
    STATE_DIR.mkdir(parents=True, exist_ok=True)
    safe = "".join(c if c.isalnum() or c in "-_." else "_" for c in key)[:80]
    path = STATE_DIR / safe
    now = time.time()
    if path.exists():
        try:
            last = float(path.read_text().strip())
        except (OSError, ValueError):
            last = 0.0
        if now - last < COOLDOWN:
            log(f"冷却中：{key}（还剩 {int(COOLDOWN - (now - last))} 秒）")
            return False
    path.write_text(str(now))
    return True


def run_incident(app: str, alert: str, window: str) -> None:
    """在后台线程里取证。失败只记日志，不影响 Kuma。"""
    try:
        proc = subprocess.run(
            [INCIDENT_BIN, "--app", app, "--alert", alert, "--window", window, "--no-notify"],
            capture_output=True, text=True, timeout=180,
        )
    except (subprocess.SubprocessError, OSError) as exc:
        log(f"取证失败（{app}）：{exc}")
        notify(f"⚠️ 取证失败：app={app}\n告警：{alert}\n原因：{exc}")
        return

    report = proc.stdout.strip()
    if proc.returncode != 0 or not report:
        err = (proc.stderr or "").strip()[:600]
        log(f"取证返回异常（{app}）exit={proc.returncode}: {err}")
        notify(f"⚠️ 取证返回异常：app={app}\n告警：{alert}\n{err}")
        return

    log(f"取证完成：app={app} 告警={alert}")
    notify(report)


class Handler(BaseHTTPRequestHandler):
    server_version = "agentforge-gateway"

    def log_message(self, fmt: str, *args) -> None:  # 压掉默认的 stderr 噪音
        log("%s %s" % (self.address_string(), fmt % args))

    def _reject(self, code: int, why: str) -> None:
        body = json.dumps({"ok": False, "error": why}, ensure_ascii=False).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self) -> None:  # 健康检查
        if self.path.startswith("/healthz"):
            body = b'{"ok":true}'
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        self._reject(404, "not found")

    def do_POST(self) -> None:
        parsed = urllib.parse.urlparse(self.path)
        if parsed.path != "/incident":
            self._reject(404, "not found")
            return

        query = urllib.parse.parse_qs(parsed.query)
        given = (query.get("token") or [""])[0]
        if not TOKEN or given != TOKEN:
            log(f"拒绝：token 不匹配（来自 {self.address_string()}）")
            self._reject(401, "bad token")
            return

        length = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(length) if length else b"{}"
        try:
            payload = json.loads(raw.decode("utf-8") or "{}")
        except json.JSONDecodeError:
            self._reject(400, "invalid json")
            return

        # Kuma 不同版本的 webhook 结构不一致：真实告警通常把字段放在 heartbeat 里，
        # 测试请求只有一个扁平的 msg。都试一遍，取不到就当作测试消息。
        hb = payload.get("heartbeat") or {}
        mon = payload.get("monitor") or {}

        def pick(*candidates: object) -> str:
            for value in candidates:
                if value:
                    return str(value)
            return ""

        name = pick(
            hb.get("MonitorName") if isinstance(hb, dict) else "",
            mon.get("name") if isinstance(mon, dict) else "",
            payload.get("MonitorName"),
            payload.get("monitorName"),
            payload.get("app"),
        )
        status = pick(
            hb.get("Status") if isinstance(hb, dict) else "",
            payload.get("Status"),
            payload.get("status"),
        )
        msg = pick(
            hb.get("Msg") if isinstance(hb, dict) else "",
            payload.get("msg"),
            payload.get("Msg"),
        )
        is_test = not name

        # 只在"出问题"时取证；恢复通知不跑
        if status and status.lower() in {"up", "1", "recovered", "ok"}:
            log(f"忽略恢复通知：{name}")
            self.send_response(200)
            self.send_header("Content-Length", "0")
            self.end_headers()
            return

        if is_test:
            # Kuma 的「测试」按钮发来的请求没有监控项名称
            log("收到测试请求：%s" % (msg or "(无消息)"))
            notify(f"✅ 告警入口连通\n来自 Kuma 的测试请求\n{msg}".strip())
            return

        mapping = load_map(MAP_FILE)
        app = mapping.get(name, "")

        # 先回 200：Kuma 的超时很短，取证可能要十几秒
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        body = json.dumps({"ok": True, "monitor": name, "app": app}, ensure_ascii=False).encode()
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

        if not app:
            log(f"未配置映射，转发原始告警：{name}")
            notify(f"🔔 告警：{name}\n{msg}\n\n（该监控项未配置取证映射）")
            return

        if not dedup_ok(f"{name}:{app}"):
            return

        log(f"触发取证：monitor={name} app={app}")
        threading.Thread(
            target=run_incident, args=(app, f"{name}:{status}", "15m"), daemon=True
        ).start()


def main() -> int:
    if "--once" in sys.argv:
        print(f"配置：{CONF}")
        print(f"绑定：{BIND}")
        print(f"token：{'已设置' if TOKEN else '未设置（所有请求都会被拒）'}")
        print(f"冷却：{COOLDOWN}s  映射文件：{MAP_FILE}")
        print(f"映射：{load_map(MAP_FILE) or '（空，所有告警只转发不取证）'}")
        return 0

    if not TOKEN:
        print("GATEWAY_TOKEN 未配置，拒绝启动（否则任何人都能触发取证）", file=sys.stderr)
        return 2

    host, _, port = BIND.rpartition(":")
    if not host:
        print(f"GATEWAY_BIND 格式应为 host:port，当前 {BIND}", file=sys.stderr)
        return 2

    server = ThreadingHTTPServer((host, int(port)), Handler)
    log(f"listening on {BIND}，冷却 {COOLDOWN}s，映射 {MAP_FILE}")
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        log("stopped")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
