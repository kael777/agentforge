"""Shared restic freshness rules for the hub timer and read-only incident report."""
from __future__ import annotations

from datetime import datetime, timezone
import json
import os
from pathlib import Path
import re
import subprocess
import sys


def rules_for(app: str | None) -> list[dict]:
    path = Path(os.environ.get("BACKUP_POLICY", "/etc/agentforge/backup-policy.json"))
    rules = json.loads(path.read_text(encoding="utf-8"))
    if not isinstance(rules, list) or not rules:
        raise ValueError("备份清单必须是非空数组")
    selected = []
    for n, rule in enumerate(rules, 1):
        if not isinstance(rule, dict):
            raise ValueError(f"备份清单第 {n} 项应为对象")
        apps = rule.get("apps", [])
        hours = rule.get("max_age_hours")
        if (not isinstance(rule.get("host"), str) or not rule["host"].strip()
                or rule.get("tag") not in ("config", "mysql", "volumes")
                or type(hours) is not int or hours <= 0
                or not isinstance(apps, list)
                or any(not isinstance(a, str) or not a for a in apps)
                or ("path" in rule and (not isinstance(rule["path"], str)
                                       or not rule["path"].startswith("/")))):
            raise ValueError(f"备份清单第 {n} 项无效，请检查 host/tag/max_age_hours/apps/path")
        if app is None or app in apps:
            selected.append(rule)
    if not selected:
        raise ValueError(f"备份清单未配置 app={app}")
    return selected


def snapshot_time(value: str) -> datetime:
    # restic uses RFC3339Nano. Python 3.10 expects microseconds and an offset.
    stamp = re.sub(r"\.(\d+)", lambda m: "." + m[1][:6].ljust(6, "0"), value)
    result = datetime.fromisoformat(stamp.replace("Z", "+00:00"))
    if result.tzinfo is None:
        raise ValueError("快照时间缺少时区")
    return result.astimezone(timezone.utc)


def check(rule: dict, snapshots: list[dict], now: datetime) -> tuple[bool, str]:
    host, tag, hours = rule["host"], rule["tag"], rule["max_age_hours"]
    path = rule.get("path")
    name = f"{host}/{tag}" + (f" {path}" if path else "")
    times = [snapshot_time(s["time"]) for s in snapshots
             if s.get("hostname") == host and tag in (s.get("tags") or [])
             and (not path or path in (s.get("paths") or []))]
    if not times:
        return False, f"{name} 无快照"
    latest = max(times)
    age = (now - latest).total_seconds() / 3600
    if age < 0:
        return False, f"{name} 快照时间在未来，请检查时钟"
    status = "超期" if age > hours else "正常"
    return age <= hours, f"{name} {status} {latest.isoformat()}（已过 {age:.1f}h，限 {hours}h）"


def inspect_backups(app: str | None = None, env: dict | None = None) -> list[tuple[bool, str]]:
    rules = rules_for(app)
    # A repository-wide --latest 1 can belong to another host or backup job.
    proc = subprocess.run(["restic", "snapshots", "--json"], env=env,
                          capture_output=True, text=True, timeout=60)
    if proc.returncode:
        raise ValueError(f"restic 查询失败，退出码 {proc.returncode}，请检查仓库与凭据")
    snaps = json.loads(proc.stdout)
    if not isinstance(snaps, list) or not all(
        isinstance(s, dict) and isinstance(s.get("time"), str)
        and all(s.get(k) is None or isinstance(s[k], list) for k in ("tags", "paths"))
        for s in snaps
    ):
        raise ValueError("restic 快照列表格式错误")
    now = datetime.now(timezone.utc)
    return [check(rule, snaps, now) for rule in rules]


CHECK_ERRORS = (OSError, ValueError, TypeError, KeyError, subprocess.SubprocessError)


def main() -> int:
    try:
        results = inspect_backups()
    except CHECK_ERRORS as exc:
        print(f"无法检查备份：{exc}", file=sys.stderr)
        return 2
    failed = [msg for ok, msg in results if not ok]
    print("\n".join(failed or [msg for _, msg in results]))
    return int(bool(failed))


if __name__ == "__main__":
    raise SystemExit(main())
