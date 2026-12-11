#!/usr/bin/env python3
"""从服务清单生成观测相关配置。

为什么存在：服务多了以后，Alloy 的抓取目标、probe 的检查列表如果手写，
加一个服务要改三处、还容易漏。把「有哪些服务」收敛成一份清单，
其他产物都从它渲染出来。

清单格式见 devops/services.json，只用标准库解析，不引入 PyYAML。

用法：
    python3 render-observability.py --services services.json --outdir /tmp/render
    python3 render-observability.py --services services.json --check

产物：
    targets.json      → Alloy 的 file_sd 输入
    probe-services.json → agentforge-probe 的输入
    units.txt         → 每个 unit 需要的 drop-in 行（打印，不写文件）

`--check` 只做校验并打印摘要，不写文件，适合放进 CI。
"""

from __future__ import annotations

import argparse
import json
import re
import sys
from pathlib import Path

NAME_RE = re.compile(r"^[a-z0-9][a-z0-9-]{0,31}$")
UNIT_RE = re.compile(r"^[a-z0-9@._-]+\.service$")
MGMT_RE = re.compile(r"^(127\.0\.0\.1|10\.88\.\d{1,3}\.\d{1,3}):(\d{2,5})$")
VALID_CHECKS = {"readyz", "business", "healthz"}


class ManifestError(Exception):
    pass


def load(path: Path) -> dict:
    if not path.is_file():
        raise ManifestError(f"清单不存在：{path}")
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except json.JSONDecodeError as exc:
        raise ManifestError(f"清单不是合法 JSON：{exc}") from exc
    if not isinstance(data, dict):
        raise ManifestError("清单顶层必须是对象")
    return data


def validate(data: dict) -> tuple[list[str], list[str]]:
    errors: list[str] = []
    warnings: list[str] = []

    instance = data.get("instance", "")
    if not NAME_RE.match(instance):
        errors.append(f"instance 非法：{instance!r}（小写字母数字与连字符）")

    services = data.get("services")
    if not isinstance(services, list) or not services:
        errors.append("services 必须是非空数组")
        return errors, warnings

    seen_names: set[str] = set()
    seen_mgmt: dict[str, str] = {}
    seen_units: dict[str, str] = {}

    for index, svc in enumerate(services):
        where = f"services[{index}]"
        if not isinstance(svc, dict):
            errors.append(f"{where}: 必须是对象")
            continue

        name = svc.get("name", "")
        if not NAME_RE.match(name):
            errors.append(f"{where}: name 非法 {name!r}")
        elif name in seen_names:
            errors.append(f"{where}: name 重复 {name!r}")
        seen_names.add(name)

        unit = svc.get("unit", "")
        if not UNIT_RE.match(unit):
            errors.append(f"{where}: unit 非法 {unit!r}")
        elif unit in seen_units:
            errors.append(f"{where}: unit 与 {seen_units[unit]} 重复")
        seen_units[unit] = name

        mgmt = svc.get("mgmt", "")
        m = MGMT_RE.match(mgmt)
        if not m:
            errors.append(f"{where}: mgmt 必须形如 127.0.0.1:55556，当前 {mgmt!r}")
        else:
            if mgmt in seen_mgmt:
                errors.append(f"{where}: mgmt 与 {seen_mgmt[mgmt]} 撞端口 → {mgmt}")
            seen_mgmt[mgmt] = name
            port = int(m.group(2))
            if port < 1024:
                warnings.append(f"{where}: mgmt 端口 {port} 小于 1024，需要特权")

        checks = svc.get("checks", [])
        if not isinstance(checks, list) or not checks:
            errors.append(f"{where}: checks 必须是非空数组")
        else:
            for c in checks:
                if c not in VALID_CHECKS:
                    errors.append(f"{where}: 未知检查项 {c!r}（可用：{', '.join(sorted(VALID_CHECKS))}）")
            if "business" in checks and not svc.get("public"):
                errors.append(f"{where}: 有 business 检查但没有 public 地址")

        public = svc.get("public", "")
        if public and not public.startswith(("http://", "https://")):
            errors.append(f"{where}: public 必须是完整 URL，当前 {public!r}")
        if "business" in checks:
            # 业务检查每分钟一次，服务多了要确认这是不是关键链路
            warnings.append(f"{where}: {name} 启用了 business 检查，确认它是关键链路")

    hub = data.get("hub_ready_url", "")
    if hub and not hub.startswith(("http://", "https://")):
        errors.append("hub_ready_url 必须是完整 URL")

    return errors, warnings


def render(data: dict) -> dict[str, str]:
    instance = data["instance"]
    services = data["services"]

    # Alloy file_sd：每个服务一个 target
    targets = [
        {
            "targets": [svc["mgmt"]],
            "labels": {
                "app": svc["name"],
                "instance": instance,
                "site": "app",
            },
        }
        for svc in services
    ]

    # probe 的输入：把 instance 和 hub 地址带上，probe 不再单独配置
    probe_payload = {
        "instance": instance,
        "hub_ready_url": data.get("hub_ready_url", ""),
        "services": [
            {
                "name": svc["name"],
                "mgmt": svc["mgmt"],
                "public": svc.get("public", ""),
                "checks": svc["checks"],
            }
            for svc in services
        ],
    }

    # 每个 unit 需要的 drop-in：统一 SyslogIdentifier，日志才能用一段配置采全
    dropin = "\n".join(
        [
            "[Service]",
            "SyslogIdentifier=agentforge",
        ]
    )
    units = "\n".join(
        [f"# /etc/systemd/system/{svc['unit']}.d/10-observability.conf\n{dropin}\n"
         for svc in services]
        + ["# 写完后：systemctl daemon-reload && systemctl restart <unit>"]
    )

    return {
        "targets.json": json.dumps(targets, ensure_ascii=False, indent=2) + "\n",
        "probe-services.json": json.dumps(probe_payload, ensure_ascii=False, indent=2) + "\n",
        "units.txt": units + "\n",
    }


def main() -> int:
    parser = argparse.ArgumentParser(description="从服务清单渲染观测配置")
    parser.add_argument("--services", required=True, help="服务清单 JSON")
    parser.add_argument("--outdir", help="输出目录")
    parser.add_argument("--check", action="store_true", help="只校验，不写文件")
    args = parser.parse_args()

    try:
        data = load(Path(args.services))
        errors, warnings = validate(data)
    except ManifestError as exc:
        print(f"错误：{exc}", file=sys.stderr)
        return 1

    for w in warnings:
        print(f"警告：{w}", file=sys.stderr)
    if errors:
        for e in errors:
            print(f"错误：{e}", file=sys.stderr)
        return 1

    artifacts = render(data)
    names = ", ".join(s["name"] for s in data["services"])
    print(f"实例 {data['instance']}，{len(data['services'])} 个服务：{names}")

    if args.check:
        print("校验通过（未写文件）")
        return 0

    if not args.outdir:
        print("错误：写文件需要 --outdir", file=sys.stderr)
        return 1

    outdir = Path(args.outdir)
    outdir.mkdir(parents=True, exist_ok=True)
    for filename, content in artifacts.items():
        (outdir / filename).write_text(content, encoding="utf-8", newline="\n")
        print(f"  {filename}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
