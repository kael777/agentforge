#!/usr/bin/env python3
"""Disposable, synthetic MySQL -> restic -> new MySQL + API/WS acceptance drill."""
from __future__ import annotations

import argparse
from contextlib import contextmanager
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import secrets
import subprocess
import tempfile
import time

ROOT = Path(__file__).resolve().parents[2]
RESTIC = "restic/restic:0.20.0"
PROBE = "python:3.12-slim"
MYSQL = ("5.7.44", "8.4.11")
DATABASES = "agentforge drill_extra"


def docker(*args, data=b"", env=None, timeout=120):
    # Only pass names of generated secrets on the command line.
    proc = subprocess.run(["docker", *args], input=data, capture_output=True,
                          timeout=timeout, env={**os.environ, **(env or {})})
    if proc.returncode:
        raise RuntimeError(f"docker {args[0]} failed: {proc.stderr.decode(errors='replace')[:500]}")
    return proc.stdout


@contextmanager
def container(image, env=None, command=()):
    flags = [flag for name in env or {} for flag in ("-e", name)]
    cid = docker("run", "-d", "--network", "none", "--hostname", "drill",
                 "--label", "agentforge.restore-drill=true", *flags, image,
                 *command, env=env).decode().strip()
    try:
        yield cid
    finally:
        # Only the ID just allocated by this invocation, including anonymous volumes.
        docker("rm", "-fv", cid)


def build(directory):
    env = dict(os.environ, GOOS="linux", GOARCH="amd64", CGO_ENABLED="0")
    for cmd in ("api", "migrate", "ws"):
        module = "ws" if cmd == "ws" else "api"
        subprocess.run(["go", "build", "-o", str(directory / cmd), "./cmd/" + cmd],
                       cwd=ROOT / "backend" / module, env=env, check=True)
    # restic is statically linked. Run the same backup entrypoint as the timer.
    with container(RESTIC, command=["version"]) as cid:
        docker("cp", cid + ":/usr/bin/restic", str(directory / "restic"))


def sql(cid, data):
    # MYSQL_PWD must not be inherited by the image's initialization server.
    return docker("exec", "-i", cid, "bash", "-c",
                  'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" exec mysql -h127.0.0.1 -uroot -BN '
                  '--default-character-set=utf8mb4', data=data)


def prepare(cid, directory):
    for cmd in ("api", "ws", "migrate", "restic"):
        docker("cp", str(directory / cmd), cid + ":/usr/local/bin/" + cmd)
    docker("exec", cid, "chmod", "+x", *["/usr/local/bin/" + name
                                          for name in ("restic", "api", "migrate", "ws")])
    deadline = time.monotonic() + 100
    while time.monotonic() < deadline:
        try:
            if sql(cid, b"SELECT 1;").strip() == b"1":
                return
        except RuntimeError:
            if docker("inspect", "-f", "{{.State.Running}}", cid).strip() != b"true":
                raise RuntimeError("MySQL initialization stopped before accepting queries")
        time.sleep(1)
    raise RuntimeError("timed out waiting for the disposable MySQL server")


def probe(cid, env, todo=""):
    for service in ("api", "ws"):
        docker("exec", "-d", cid, service)
    return docker("run", "--rm", "-i", "--network", "container:" + cid,
                  "-e", "DRILL_PASSWORD", "-e", "TODO_ID", PROBE, "python3", "-",
                  env={"DRILL_PASSWORD": env["DRILL_PASSWORD"], "TODO_ID": todo},
                  data=(ROOT / "devops/tests/drill_probe.py").read_bytes()).decode().strip()


def verify_tables(cid):
    rows = sql(cid, b"""
        SELECT COUNT(*) FROM agentforge.users;
        SELECT COUNT(*) FROM agentforge.todos;
        SELECT COUNT(*) FROM agentforge.schema_migrations;
        SELECT v FROM drill_extra.marker;
    """).splitlines()
    if rows[:2] != [b"2", b"1"] or int(rows[2]) < 2 or rows[3] != b"verified":
        raise RuntimeError("unexpected table contents")
    return rows


def drill(version, directory):
    mysql = "mysql:" + version
    password = secrets.token_hex(16)
    env = dict(MYSQL_ROOT_PASSWORD=password,
               RESTIC_PASSWORD=secrets.token_hex(24), RESTIC_REPOSITORY="/tmp/repo",
               DATABASE_DSN=f"root:{password}@tcp(127.0.0.1:3306)/agentforge?parseTime=true&charset=utf8mb4",
               DRILL_PASSWORD=secrets.token_hex(16), JWT_SECRET=secrets.token_hex(32),
               WS_TICKET_SECRET=secrets.token_hex(32), WS_ALLOWED_ORIGINS="http://localhost:5173",
               HTTP_ADDR="127.0.0.1:55555", WS_ADDR="127.0.0.1:8090")
    started = time.monotonic()
    with container(mysql, env) as src:
        prepare(src, directory)
        sql(src, b"""
            CREATE DATABASE agentforge CHARACTER SET utf8mb4;
            CREATE DATABASE drill_extra;
            CREATE TABLE drill_extra.marker (v VARCHAR(32));
            INSERT INTO drill_extra.marker VALUES ('verified');
        """)
        for _ in range(2):
            docker("exec", src, "migrate")
        todo = probe(src, env)
        before = verify_tables(src)
        docker("cp", str(ROOT / "devops/scripts/agentforge-backup.sh"), src + ":/tmp/backup.sh")
        docker("exec", src, "bash", "-ec", r'''
            umask 077
            mkdir -p /etc/restic
            printf '%s\n' "$RESTIC_PASSWORD" > /etc/restic/password
            printf '[client]\nuser=root\npassword=%s\n' "$MYSQL_ROOT_PASSWORD" > /etc/restic/mysql.cnf
            printf 'export RESTIC_REPOSITORY=/tmp/repo\n' > /etc/restic/env
            unset RESTIC_PASSWORD
            export RESTIC_PASSWORD_FILE=/etc/restic/password
            restic init
            # The minimal MySQL images have no hostname(1).
            hostname() { printf '%s\n' "$HOSTNAME"; }
            export -f hostname
            # Failure injection must never create a successful empty snapshot.
            if BACKUP_DBS=missing_drill_db bash /tmp/backup.sh mysql; then
                echo "missing database unexpectedly backed up" >&2
                exit 1
            fi
            BACKUP_DBS="agentforge drill_extra" GTID_PURGED_OFF=1 bash /tmp/backup.sh mysql
            restic check --read-data
        ''')
        snapshots = json.loads(docker("exec", src, "restic", "snapshots", "--json"))
        if len(snapshots) != 1 or "mysql" not in snapshots[0]["tags"]:
            raise RuntimeError("expected one MySQL backup")
        snapshot = snapshots[0]
        repo = docker("cp", src + ":/tmp/repo", "-")
    # Source is gone. Only the disposable repository tar and generated keys remain.
    recovery = time.monotonic()
    with container(mysql, env) as dst:
        prepare(dst, directory)
        docker("cp", "-", dst + ":/tmp", data=repo)
        dump = docker("exec", dst, "restic", "dump", snapshot["id"],
                      "/mysql/drill/" + DATABASES.replace(" ", "+") + ".sql")
        if not dump:
            raise RuntimeError("restored database dump is empty")
        sql(dst, dump)
        if verify_tables(dst) != before:
            raise RuntimeError("row counts differ after restore")
        if probe(dst, env, todo) != todo:
            raise RuntimeError("application validation failed")
        elapsed = time.monotonic() - recovery
    return dict(verified_at=datetime.now(timezone.utc).isoformat(), mysql=version,
                snapshot=snapshot["short_id"], dump_bytes=len(dump),
                databases=2, users=2, todos=1, migrations=int(before[2]),
                api_ws="passed", failed_dump_rejected=True, recovery_seconds=round(elapsed, 2),
                total_seconds=round(time.monotonic() - started, 2))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--mysql", choices=MYSQL, help="default: run both versions")
    args = parser.parse_args()
    endpoint = os.environ.get("DOCKER_HOST") or docker(
        "context", "inspect", "--format", "{{.Endpoints.docker.Host}}").decode().strip()
    if not endpoint.startswith(("unix://", "npipe://")):
        parser.error("use a local Docker context for this drill")
    versions = [args.mysql] if args.mysql else MYSQL
    for image in [PROBE, RESTIC, *("mysql:" + version for version in versions)]:
        try:
            docker("image", "inspect", image)
        except RuntimeError:
            docker("pull", image, timeout=480)
    with tempfile.TemporaryDirectory(prefix="agentforge-drill-") as tmp:
        directory = Path(tmp)
        build(directory)
        for version in versions:
            print(json.dumps(drill(version, directory)), flush=True)


if __name__ == "__main__":
    main()
