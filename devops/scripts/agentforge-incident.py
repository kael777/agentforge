#!/usr/bin/env python3
"""agentforge-incident —— 故障取证脚本（只读）

给一个服务名，从 Loki 与 Prometheus 拉固定几类证据，拼成一份报告：
打印、存 JSON、可选推 Telegram。

设计取舍：
  - **不做自由探索**。证据类别是固定的（错误日志、5xx、P95、up、最近备份），
    因为排障需要的就是这几类；固定的查询让每次输出结构一致、可对比、成本可算。
  - **模型不在这里**。这一步只采事实；阶段 2 才把这份事实喂给模型写摘要，
    那时模型只改措辞，不改采集内容。
  - **明确列出没查到的东西**。报告最后一节写"没查的"，比编一个原因有用。

用法：
    agentforge-incident --app api
    agentforge-incident --app api --window 30m --alert readyz_down
    agentforge-incident --app api --no-notify          # 只打印，不发消息
    agentforge-incident --app api --json               # 只输出 JSON

依赖：python3（标准库）、curl 不需要（用 urllib）、restic（可选，查备份状态）
配置：
    /etc/agentforge/obs-readonly   只读查询凭据
    /etc/agentforge/notify.conf    通知凭据（可选）
"""

from __future__ import annotations

import argparse
import base64
import json
import os
import re
import subprocess
import sys
import urllib.error
import urllib.parse
import urllib.request
from dataclasses import dataclass, field
from datetime import datetime, timedelta, timezone

OBS_CONF = os.environ.get("OBS_CONF", "/etc/agentforge/obs-readonly")
NOTIFY_CONF = os.environ.get("NOTIFY_CONF", "/etc/agentforge/notify.conf")
RESTIC_ENV = os.environ.get("RESTIC_ENV", "/etc/restic/env")
OUT_DIR = os.environ.get("INCIDENT_OUT", "/var/lib/agentforge-incident")

WINDOW_RE = re.compile(r"^(\d+)([smhd])$")
UNIT_SECONDS = {"s": 1, "m": 60, "h": 3600, "d": 86400}


@dataclass
class Evidence:
    """一项证据：查到了什么、失败原因是什么。"""

    name: str
    ok: bool
    summary: str
    detail: list[str] = field(default_factory=list)
    note: str = ""


@dataclass
class Report:
    app: str
    window: str
    started_at: datetime
    alert: str
    items: list[Evidence] = field(default_factory=list)

    def add(self, item: Evidence) -> None:
        self.items.append(item)

    @property
    def missing(self) -> list[Evidence]:
        return [i for i in self.items if not i.ok]

    def to_text(self) -> str:
        lines: list[str] = []
        lines.append(f"[INCIDENT] app={self.app} window={self.window}")
        if self.alert:
            lines.append(f"告警类型：{self.alert}")
        lines.append(f"生成时间：{self.started_at.strftime('%Y-%m-%d %H:%M:%S UTC')}")

        for item in self.items:
            head = "✓" if item.ok else "✗"
            lines.append("")
            lines.append(f"{head} {item.name}：{item.summary}")
            for d in item.detail:
                lines.append(f"    {d}")
            if item.note:
                lines.append(f"    （{item.note}）")

        lines.append("")
        if self.missing:
            lines.append("## 没查到的")
            for item in self.missing:
                lines.append(f"  - {item.name}：{item.summary}")
        else:
            lines.append("## 没查到的")
            lines.append("  （无，所有证据项都取到了）")

        lines.append("")
        lines.append("## 说明")
        lines.append("  本报告只包含采集到的事实，不含推测。原因判断请结合本时间段内的变更。")
        lines.append("  证据链接：" f"{self.app} 的日志在 Grafana 里按 app/instance 过滤即可。")
        return "\n".join(lines)

    def to_dict(self) -> dict:
        return {
            "app": self.app,
            "window": self.window,
            "alert": self.alert,
            "generated_at": self.started_at.isoformat(),
            "items": [
                {
                    "name": i.name,
                    "ok": i.ok,
                    "summary": i.summary,
                    "detail": i.detail,
                    "note": i.note,
                }
                for i in self.items
            ],
        }


def load_env_file(path: str) -> dict[str, str]:
    """读 KEY=VALUE 或 export KEY=VALUE 形式的文件，容忍引号。"""
    result: dict[str, str] = {}
    try:
        with open(path, encoding="utf-8") as fh:
            for raw in fh:
                line = raw.strip()
                if not line or line.startswith("#"):
                    continue
                if line.startswith("export "):
                    line = line[len("export "):]
                if "=" not in line:
                    continue
                key, _, value = line.partition("=")
                value = value.strip().strip("'\"")
                result[key.strip()] = value
    except OSError:
        pass
    return result


class Api:
    """带 basic auth 的 GET，只读。"""

    def __init__(self, base: str, user: str, password: str, timeout: float = 10.0):
        self.base = base.rstrip("/")
        self.timeout = timeout
        token = base64.b64encode(f"{user}:{password}".encode()).decode()
        self.headers = {"Authorization": f"Basic {token}", "Accept": "application/json"}

    def get(self, path: str, params: dict[str, str]) -> dict:
        url = f"{self.base}{path}?{urllib.parse.urlencode(params)}"
        req = urllib.request.Request(url, headers=self.headers)
        with urllib.request.urlopen(req, timeout=self.timeout) as resp:
            return json.loads(resp.read().decode("utf-8"))


def collect_logs(loki: Api, app: str, start: int, end: int) -> Evidence:
    query = '{app="%s"} | json | level="ERROR"' % app
    try:
        data = loki.get(
            "/loki/api/v1/query_range",
            {"query": query, "start": str(start), "end": str(end), "limit": "50", "direction": "backward"},
        )
    except (urllib.error.URLError, urllib.error.HTTPError, TimeoutError) as exc:
        return Evidence("错误日志", False, f"查询失败：{exc}")

    streams = data.get("data", {}).get("result", [])
    entries: list[str] = []
    for stream in streams:
        for ts, line in stream.get("values", []):
            nanos = int(ts)
            when = datetime.fromtimestamp(nanos / 1e9, tz=timezone.utc).strftime("%H:%M:%S")
            try:
                parsed = json.loads(line)
                msg = parsed.get("msg") or parsed.get("message") or line
                extra = parsed.get("error") or ""
                text = f"{when} {msg}" + (f" | {extra}" if extra else "")
            except (json.JSONDecodeError, AttributeError):
                text = f"{when} {line[:200]}"
            entries.append(text)

    if not entries:
        # 这里保持 ok=True 但注明歧义：查不到错误日志有两种可能——
        # 真的没错误，或者日志压根没进来。区分办法是看 Loki 里有没有这个 app 的任何日志。
        return Evidence("错误日志", True, "窗口内没有 level=ERROR 的日志",
                        note="可能真的没错误，也可能日志没采到；用 {app=\"...\"} 不加过滤再查一次即可确认")

    total = len(entries)
    shown = entries[:10]
    return Evidence("错误日志", True, f"{total} 条（最多显示 10 条）", shown,
                    note="完整内容在 Loki 里按 {app=...} | json | level=\"ERROR\" 查")


def query_scalar(prom: Api, expr: str) -> float | None:
    data = prom.get("/api/v1/query", {"query": expr})
    result = data.get("data", {}).get("result", [])
    if not result:
        return None
    try:
        return float(result[0]["value"][1])
    except (KeyError, IndexError, ValueError):
        return None


def collect_5xx(prom: Api, app: str) -> Evidence:
    """注意：带 status 标签的计数器是**懒创建**的。

    http_requests_total{status="500"} 只在第一次出现 500 时才产生序列。
    所以"查不到 5xx"有两种完全不同的含义：
      - 确实没有 5xx（正常）
      - http_requests_total 本身没采到（异常）

    区分办法：先确认不带 status 过滤的总请求量是否存在。
    """
    try:
        total = query_scalar(prom, f'sum(rate(http_requests_total{{app="{app}"}}[5m]))')
    except (urllib.error.URLError, urllib.error.HTTPError, TimeoutError) as exc:
        return Evidence("5xx 速率", False, f"查询失败：{exc}")

    if total is None:
        return Evidence("5xx 速率", False,
                        "没有 http_requests_total 序列：指标未采集或 app 标签不对")

    try:
        five = query_scalar(prom, f'sum(rate(http_requests_total{{app="{app}",status=~"5.."}}[5m]))')
    except (urllib.error.URLError, urllib.error.HTTPError, TimeoutError) as exc:
        return Evidence("5xx 速率", False, f"查询失败：{exc}")

    if five is None:
        # 总请求有、5xx 没有 → 窗口内没发生过 5xx，是正常状态
        return Evidence("5xx 速率", True,
                        f"0.00 次/秒（总请求 {total:.2f}/s，窗口内无 5xx）")
    ratio = (five / total * 100) if total else 0.0
    return Evidence("5xx 速率", True, f"{five:.2f} 次/秒（占总请求 {ratio:.1f}%）")


def collect_p95(prom: Api, app: str) -> Evidence:
    expr = (
        "histogram_quantile(0.95, "
        f'sum by (le) (rate(http_request_duration_seconds_bucket{{app="{app}"}}[5m])))'
    )
    try:
        value = query_scalar(prom, expr)
    except (urllib.error.URLError, urllib.error.HTTPError, TimeoutError) as exc:
        return Evidence("P95 延迟", False, f"查询失败：{exc}")
    if value is None:
        return Evidence("P95 延迟", False, "没有序列：指标未采集或 app 标签不对")
    return Evidence("P95 延迟", True, f"{value * 1000:.0f} ms")


def collect_up(prom: Api, app: str) -> Evidence:
    expr = f'up{{app="{app}"}}'
    try:
        data = prom.get("/api/v1/query", {"query": expr})
    except (urllib.error.URLError, urllib.error.HTTPError, TimeoutError) as exc:
        return Evidence("抓取目标", False, f"查询失败：{exc}")
    result = data.get("data", {}).get("result", [])
    if not result:
        return Evidence("抓取目标", False, "Prometheus 里没有这个 app 的目标",
                        note="说明采集链路断了，指标不可信")
    states = []
    for r in result:
        value = r.get("value", ["", ""])[1]
        states.append(f"{r['metric'].get('instance', '?')}={value}")
    ok = all(s.endswith("=1") for s in states)
    return Evidence("抓取目标", ok, "、".join(states),
                    note="" if ok else "值为 0 表示这个目标采集失败")


def collect_backup() -> Evidence:
    """最近一次备份。没有 restic 配置就明确说"没查到"，不要静默。"""
    if not os.path.isfile(RESTIC_ENV):
        return Evidence("最近备份", False, "未配置 restic（本机不是备份机）")
    if not os.path.isfile("/usr/local/bin/restic") and not any(
        os.access(os.path.join(p, "restic"), os.X_OK) for p in os.environ.get("PATH", "").split(":")
    ):
        return Evidence("最近备份", False, "restic 未安装")
    try:
        env = dict(os.environ)
        env.update(load_env_file(RESTIC_ENV))
        # systemd 服务与 gateway 都不设 HOME；restic 找不到缓存目录会直接失败。
        # 与 agentforge-backup.sh 里同一个坑，必须同样兜底。
        if not env.get("RESTIC_CACHE_DIR") and not env.get("HOME"):
            env["RESTIC_CACHE_DIR"] = "/var/cache/restic"
        proc = subprocess.run(
            ["restic", "snapshots", "--latest", "1", "--json"],
            env=env, capture_output=True, text=True, timeout=30,
        )
    except (subprocess.SubprocessError, OSError) as exc:
        return Evidence("最近备份", False, f"调用 restic 失败：{exc}")

    if proc.returncode != 0:
        # restic --json 会把错误以 JSON 打到 stdout，直接贴出来会污染报告
        raw = (proc.stderr or proc.stdout or "").strip().splitlines()
        first = raw[0][:200] if raw else "(无输出)"
        return Evidence("最近备份", False, f"restic 退出码 {proc.returncode}：{first}")
    try:
        snaps = json.loads(proc.stdout or "[]")
    except json.JSONDecodeError:
        return Evidence("最近备份", False, "restic 输出不是 JSON")
    if not snaps:
        return Evidence("最近备份", False, "仓库里没有快照",
                        note="这比备份失败更严重：一次都没跑成功过")
    snap = snaps[0]
    tags = ",".join(snap.get("tags") or [])
    return Evidence("最近备份", True,
                    f"{snap.get('time', '?')} host={snap.get('hostname', '?')} tags={tags}",
                    note="只看有没有，不验证能否恢复；恢复演练是单独的动作")


def send_telegram(text: str) -> tuple[bool, str]:
    conf = load_env_file(NOTIFY_CONF)
    if conf.get("NOTIFY_KIND", "telegram") != "telegram":
        return False, f"通知类型 {conf.get('NOTIFY_KIND')} 不是 telegram，跳过"
    token = conf.get("TELEGRAM_TOKEN", "")
    chat = conf.get("TELEGRAM_CHAT_ID", "")
    if not token or not chat:
        return False, "notify.conf 缺 TELEGRAM_TOKEN / TELEGRAM_CHAT_ID"

    payload = json.dumps(
        {"chat_id": chat, "text": text[:4000], "disable_web_page_preview": True},
        ensure_ascii=False,
    ).encode("utf-8")
    url = f"https://api.telegram.org/bot{token}/sendMessage"
    req = urllib.request.Request(url, data=payload, headers={"Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=15) as resp:
            body = json.loads(resp.read().decode("utf-8"))
    except (urllib.error.URLError, TimeoutError) as exc:
        return False, f"发送失败：{exc}"
    return bool(body.get("ok")), "" if body.get("ok") else str(body)


def main() -> int:
    parser = argparse.ArgumentParser(description="只读故障取证")
    parser.add_argument("--app", required=True, help="服务名（对应日志与指标的 app 标签）")
    parser.add_argument("--window", default="10m", help="取证窗口，如 10m / 1h（默认 10m）")
    parser.add_argument("--alert", default="", help="告警类型，写进报告抬头")
    parser.add_argument("--no-notify", action="store_true", help="只打印，不发 Telegram")
    parser.add_argument("--json", action="store_true", help="只输出 JSON")
    args = parser.parse_args()

    m = WINDOW_RE.match(args.window)
    if not m:
        print(f"窗口格式错误：{args.window}（示例 10m / 1h / 2d）", file=sys.stderr)
        return 2
    seconds = int(m.group(1)) * UNIT_SECONDS[m.group(2)]

    obs = load_env_file(OBS_CONF)
    if not obs.get("OBS_USER") or not obs.get("OBS_PASS"):
        print(f"读不到只读凭据：{OBS_CONF}（需要 OBS_USER / OBS_PASS）", file=sys.stderr)
        return 2

    loki = Api(obs.get("LOKI_URL", "http://10.88.0.1:3100"), obs["OBS_USER"], obs["OBS_PASS"])
    prom = Api(obs.get("PROM_URL", "http://10.88.0.1:9091"), obs["OBS_USER"], obs["OBS_PASS"])

    now = datetime.now(timezone.utc)
    start = int((now - timedelta(seconds=seconds)).timestamp())
    end = int(now.timestamp())

    report = Report(app=args.app, window=args.window, started_at=now, alert=args.alert)

    # 采集链是有依赖的：目标没被采到，后续指标必然缺失。
    # 把它们并列成三条"失败"会误导——真实原因只有一个。
    up_evidence = collect_up(prom, args.app)
    report.add(up_evidence)
    if up_evidence.ok:
        report.add(collect_5xx(prom, args.app))
        report.add(collect_p95(prom, args.app))
    else:
        report.add(Evidence(
            "5xx 速率与 P95 延迟", False,
            "跳过：抓取目标不可用，指标必然缺失，不是独立故障",
            note="先修采集（up=0），再判断业务指标",
        ))
    report.add(collect_logs(loki, args.app, start, end))
    report.add(collect_backup())

    text = report.to_text()

    if args.json:
        print(json.dumps(report.to_dict(), ensure_ascii=False, indent=2))
    else:
        print(text)

    os.makedirs(OUT_DIR, exist_ok=True)
    stamp = now.strftime("%Y%m%dT%H%M%SZ")
    out_file = os.path.join(OUT_DIR, f"{stamp}-{args.app}.json")
    try:
        with open(out_file, "w", encoding="utf-8") as fh:
            json.dump(report.to_dict(), fh, ensure_ascii=False, indent=2)
    except OSError as exc:
        print(f"写审计文件失败：{exc}", file=sys.stderr)

    if not args.no_notify:
        ok, err = send_telegram(text)
        if not ok:
            print(f"通知未发送：{err}", file=sys.stderr)

    # 有证据项失败时返回 0：报告本身是成功的交付物，
    # "没查到" 已经在报告里写明了。调用方需要区分时看 JSON。
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
