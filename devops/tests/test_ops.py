"""Run real Bash entrypoints in a network-disabled Linux container."""
from datetime import datetime, timedelta, timezone
import hashlib
import json
from pathlib import Path
import subprocess
import tarfile
import tempfile
import unittest

SCRIPTS = Path(__file__).resolve().parents[1] / "scripts"


class Entrypoints(unittest.TestCase):
    def test_script_syntax(self):
        for path in SCRIPTS.iterdir():
            if not path.is_file():
                continue
            with self.subTest(script=path.name):
                if path.suffix == ".py":
                    compile(path.read_bytes(), str(path), "exec")
                if path.read_bytes().startswith(b"#!/usr/bin/env bash"):
                    subprocess.run(["bash", "-n", path], check=True)


class Sandbox(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.env = dict(PATH=f"{self.root}:/usr/local/bin:/usr/bin:/bin",
                        HOME=tmp.name, T=tmp.name, LANG="C.UTF-8",
                        NOTIFY_CONF=str(self.root / "notify.conf"))
        self.stub("curl", 'echo "$*" >> "$T/requests"; cat >> "$T/alerts"')

    def stub(self, name, body):
        path = self.root / name
        path.write_text("#!/bin/bash\n" + body + "\n")
        path.chmod(0o755)

    def invoke(self, script, *args, ok=True):
        p = subprocess.run(["bash", SCRIPTS / script, *args], env=self.env,
                           cwd=self.root, input="", capture_output=True, text=True, timeout=15)
        self.assertEqual(p.returncode == 0, ok, p.stdout + p.stderr)
        return p.stdout + p.stderr


class Release(Sandbox):
    def setUp(self):
        super().setUp()
        r = self.root
        self.old = r / "releases" / "previous"
        (self.old / "web/dist").mkdir(parents=True)
        (self.old / "web/dist/index.html").write_text("old")
        self.current = r / "current"
        self.current.symlink_to(self.old)
        self.env.update(APP_ROOT=str(r), ENV_DIR=str(r), LOG_DIR=str(r),
                        LOCK_FILE=str(r / "lock"), NOTIFY_SCRIPT=str(r / "notify"),
                        HEALTH_TIMEOUT="1")
        self.stub("id", "echo 0")
        self.stub("chown", "exit 0")
        self.stub("notify", 'echo "$1" >> "$T/events"')
        (r / "events").touch()
        self.stub("systemctl", '''
target=$(basename "$(readlink -f "$T/current")")
echo "$target" >> "$T/restarted"
[[ "$FAIL_RESTART" != all && ( "$FAIL_RESTART" != new || "$target" == previous ) ]]
''')
        self.stub("curl", '''
target=$(basename "$(readlink -f "$T/current")")
echo "$target" >> "$T/probed"
[[ "$FAIL_PROBE" != all && ( "$FAIL_PROBE" != new || "$target" == previous ) ]]
''')
        (r / "api.env").write_text("HTTP_ADDR=127.0.0.1:12345\n")
        self.archive = r / "agentforge_v1.0.0_linux_amd64.tar.gz"
        self.bundle()

    def bundle(self, web=True):
        with tarfile.open(self.archive, "w:gz") as archive:
            for name in ("api", "migrate", "ws"):
                self.stub(name, 'exit "${MIGRATION_STATUS:-0}"')
                archive.add(self.root / name, arcname=name)
            if web:
                (self.root / "index").write_text("new")
                archive.add(self.root / "index", arcname="web/dist/index.html")
        self.sha = Path(str(self.archive) + ".sha256")
        self.sha.write_text(hashlib.sha256(self.archive.read_bytes()).hexdigest())

    def deploy(self, event):
        self.invoke("agentforge-release", "v1.0.0", self.archive, "--require-checksum",
                    ok=event == "SUCCESS")
        self.assertEqual((self.root / "events").read_text().splitlines(), [event])

    def test_failed_restart_restores_previous_and_checks_health(self):
        self.env["FAIL_RESTART"] = "new"
        self.deploy("ROLLBACK")
        self.assertEqual(self.current.resolve(), self.old)
        self.assertEqual((self.root / "probed").read_text().strip(), "previous")

    def test_failed_rollback_restart_never_claims_recovery(self):
        self.env["FAIL_RESTART"] = "all"
        self.deploy("FAILED")
        self.assertEqual(self.current.resolve(), self.old)

    def test_unhealthy_release_rolls_back(self):
        self.env["FAIL_PROBE"] = "new"
        self.deploy("ROLLBACK")
        self.assertEqual(self.current.resolve(), self.old)

    def test_unhealthy_after_rollback_requires_intervention(self):
        self.env["FAIL_PROBE"] = "all"
        self.deploy("FAILED")
        self.assertEqual(self.current.resolve(), self.old)

    def test_failed_first_release_has_no_previous_target(self):
        self.current.unlink()
        self.env["FAIL_RESTART"] = "new"
        self.deploy("FAILED")
        self.assertTrue(self.current.resolve(strict=True).is_dir())
        self.assertEqual(len((self.root / "restarted").read_text().splitlines()), 1)

    def test_migration_failure_does_not_switch(self):
        self.env["MIGRATION_STATUS"] = "1"
        self.deploy("FAILED")
        self.assertEqual(self.current.resolve(), self.old)
        self.assertFalse((self.root / "restarted").exists())

    def test_bundled_web_takes_priority(self):
        self.deploy("SUCCESS")
        self.assertEqual((self.current / "web/dist/index.html").read_text(), "new")
        self.assertFalse((self.current / "web/web").exists())

    def test_backend_only_keeps_previous_web(self):
        self.bundle(web=False)
        self.deploy("SUCCESS")
        self.assertEqual((self.current / "web/dist/index.html").read_text(), "old")

    def test_packaging_excludes_web_and_produces_usable_checksums(self):
        self.sha.unlink()
        (self.root / "assets").mkdir()
        for platform in ["windows_amd64.zip", "linux_arm64.tar.gz",
                         "darwin_arm64.tar.gz", "darwin_amd64.tar.gz"]:
            (self.root / ("agentforge_v1.0.0_" + platform)).write_bytes(b"archive")
        self.invoke("release-checksums.sh", self.root, "v1.0.0")
        self.assertEqual(len((self.root / "checksums.txt").read_text().splitlines()), 5)
        subprocess.run(["sha256sum", "-c", "checksums.txt"], cwd=self.root, check=True,
                       stdout=subprocess.DEVNULL)
        self.deploy("SUCCESS")

    def test_tampered_package_is_rejected(self):
        self.sha.write_text("0000")
        self.invoke("agentforge-release", "v1.0.0", self.archive, ok=False)
        self.assertEqual(self.current.resolve(), self.old)
        self.assertFalse((self.root / "restarted").exists())


class Backup(Sandbox):
    def test_bootstrap_freshness_is_opt_in_and_hub_only(self):
        self.stub("systemctl", "exit 0")
        common = ["--source", str(SCRIPTS.parents[1]), "--dry-run", "--role"]
        timer = "enable --now agentforge-backup-freshness.timer"
        script = "agentforge-bootstrap.sh"
        self.assertNotIn(timer, self.invoke(script, *common, "hub"))
        self.assertIn(timer, self.invoke(script, *common, "hub", "--with-freshness"))
        self.invoke(script, *common, "app", "--with-freshness", ok=False)

    def setUp(self):
        super().setUp()
        r = self.root
        self.env.update(RESTIC_ENV=str(r / "env"), RESTIC_PASSWORD_FILE=str(r / "password"),
                        COMPOSE_DIR=str(r / "grafana"), KUMA_DIR=str(r / "uptime-kuma"))
        (r / "password").write_text("test")
        (r / "env").touch()
        (r / "notify.conf").write_text("TELEGRAM_TOKEN=dummy\nTELEGRAM_CHAT_ID=0\n")
        self.stub("curl", 'echo "$*" >> "$T/alerts"')
        for name in ("grafana", "uptime-kuma"):
            (r / name).mkdir()
            (r / name / "running").touch()
        self.stub("restic", '''
if [[ "$1" == snapshots ]]; then cat "$T/snapshots"; exit $?; fi
if [[ -n "$INTERRUPT" ]]; then kill -TERM "$PPID"; fi
[[ -z "$FAIL_RESTIC" ]]
''')
        self.stub("docker", '''
svc=$(basename "$PWD")
case "$1 $2" in
  'compose ps')
    [[ -f running ]] && echo "$svc"
    exit 0 ;;
  'compose stop')
    [[ "$FAIL_STOP" != "$svc" ]] || exit 1
    rm -f running ;;
  'compose start')
    [[ "$FAIL_START" != "$svc" ]] || exit 1
    touch running ;;
  'volume inspect') [[ -z "$MISSING" ]] ;;
  *) if [[ "$1" == inspect ]]; then echo "${HEALTH:-healthy}"; else exit 2; fi ;;
esac
''')

    def volumes(self, ok=False, **variables):
        self.env.update(variables)
        self.invoke("agentforge-backup.sh", "volumes", ok=ok)
        self.assertEqual((self.root / "alerts").exists(), not ok)

    def test_second_stop_failure_recovers_grafana(self):
        self.volumes(FAIL_STOP="uptime-kuma")
        self.assertTrue((self.root / "grafana/running").exists())

    def test_restore_failure_fails_backup_but_attempts_both(self):
        self.volumes(FAIL_START="grafana")
        self.assertTrue((self.root / "uptime-kuma/running").exists())

    def test_failed_backup_restarts_services(self):
        self.volumes(FAIL_RESTIC="yes")
        for name in ("grafana", "uptime-kuma"):
            self.assertTrue((self.root / name / "running").exists())

    def test_interrupted_backup_also_recovers_services(self):
        self.volumes(INTERRUPT="yes")
        for name in ("grafana", "uptime-kuma"):
            self.assertTrue((self.root / name / "running").exists())

    def test_unhealthy_service_after_start_is_reported(self):
        self.volumes(HEALTH="unhealthy")

    def test_previous_stopped_state_is_preserved(self):
        state = self.root / "uptime-kuma/running"
        state.unlink()
        self.volumes(ok=True)
        self.assertFalse(state.exists())

    def test_missing_volume_is_not_a_successful_backup(self):
        self.volumes(MISSING="1")

    def freshness(self, snapshots, ok=False, rules=None):
        if rules is None:
            rules = [dict(host="db", tag="mysql", path="/mysql/db/app.sql",
                          apps=["api"], max_age_hours=30)]
        policy = self.root / "policy.json"
        policy.write_text(json.dumps(rules))
        self.env["BACKUP_POLICY"] = str(policy)
        (self.root / "snapshots").write_text(json.dumps(snapshots))
        output = self.invoke("agentforge-backup.sh", "freshness", ok=ok)
        self.assertEqual((self.root / "alerts").exists(), not ok)
        return output

    @staticmethod
    def snap(age):
        stamp = datetime.now(timezone.utc) - timedelta(hours=age)
        return dict(time=stamp.isoformat(), hostname="db", tags=["prod", "mysql"],
                    paths=["/mysql/db/app.sql"])

    def test_newest_matching_snapshot_is_fresh(self):
        self.freshness([self.snap(90), self.snap(2), self.snap(40)], ok=True)

    def test_other_hosts_tags_and_paths_do_not_hide_overdue_job(self):
        output = self.freshness([dict(self.snap(1), hostname="other"),
                                 dict(self.snap(2), tags=["config"]),
                                 dict(self.snap(3), paths=["/mysql/db/other.sql"]),
                                 self.snap(40)])
        self.assertIn("超期", output)
        self.assertIn("db/mysql", (self.root / "alerts").read_text())

    def test_missing_backups_are_alerted(self):
        self.assertIn("无快照", self.freshness([]))

    def test_empty_policy_cannot_pass(self):
        self.assertIn("清单", self.freshness([], rules=[]))

    def test_snapshot_list_error_is_not_a_missing_snapshot(self):
        self.stub("restic", "exit 11")
        self.assertIn("查询失败", self.freshness([]))

    def test_malformed_tags_cannot_match_as_substrings(self):
        self.assertIn("格式错误", self.freshness([dict(self.snap(1), tags="old-mysql")]))

    def test_future_snapshot_cannot_suppress_alerts(self):
        self.assertIn("未来", self.freshness([self.snap(-2)]))
