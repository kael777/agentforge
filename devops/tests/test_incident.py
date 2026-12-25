import contextlib
import io
import json
import os
from pathlib import Path
import runpy
import sys
import tempfile
import unittest
from unittest.mock import patch

SCRIPTS = Path(__file__).resolve().parents[1] / "scripts"
sys.path.insert(0, str(SCRIPTS))
incident = runpy.run_path(str(SCRIPTS / "agentforge-incident.py"))


class Queries:
    def __init__(self):
        self.queries = []
        self.logs = None

    def get(self, path, params):
        if "loki" in path:
            self.logs = params
            return {"data": {"result": []}}
        self.queries.append(params["query"])
        return {"data": {"result": [{"value": [0, "1"], "metric": {"instance": "one"}}]}}


class Incident(unittest.TestCase):
    def report(self, window="1h", status=0):
        q = Queries()
        main = incident["main"]
        with tempfile.TemporaryDirectory() as tmp:
            out, err = io.StringIO(), io.StringIO()
            with patch.dict(main.__globals__, {
                "Api": lambda *_: q, "OUT_DIR": tmp, "RESTIC_ENV": tmp + "/missing",
                "load_env_file": lambda _: {"OBS_USER": "test", "OBS_PASS": "test"},
            }), patch.object(sys, "argv", ["incident", "--app", "api", "--window", window,
                                          "--no-notify", "--json"]), contextlib.redirect_stdout(out), \
                    contextlib.redirect_stderr(err):
                self.assertEqual(main(), status)
            if not status:
                self.assertEqual(json.loads(out.getvalue()),
                                 json.loads(next(Path(tmp).glob("*.json")).read_text()))
            else:
                self.assertTrue(err.getvalue())
        return q

    def test_window_applies_to_metrics_and_logs(self):
        q = self.report()
        self.assertEqual(int(q.logs["end"]) - int(q.logs["start"]), 3600)
        rates = [s for s in q.queries if "rate(" in s]
        self.assertEqual(len(rates), 3)
        for expr in rates:
            self.assertIn("[1h]", expr)

    def test_invalid_window_does_not_query(self):
        self.assertFalse(self.report("0m", 2).queries)

    def test_nonfinite_is_not_latency(self):
        q = Queries()
        for value in ["NaN", "+Inf", "-Inf"]:
            q.get = lambda *_: {"data": {"result": [{"value": [1, value]}]}}
            self.assertFalse(incident["collect_p95"](q, "api").ok)

    def test_zero_traffic_has_no_error_fraction(self):
        q = Queries()
        q.get = lambda *_: {"data": {"result": [{"value": [1, "0"]}]}}
        self.assertNotIn("%", incident["collect_5xx"](q, "api").summary)

    def test_missing_5xx_is_valid_with_a_total(self):
        q = Queries()
        q.get = lambda _, params: {"data": {"result": [] if "status=" in params["query"]
                                            else [{"value": [1, "1"]}]}}
        self.assertTrue(incident["collect_5xx"](q, "api").ok)

    def test_backup_is_scoped_by_app(self):
        collect = incident["collect_backup"]
        with tempfile.TemporaryDirectory() as tmp:
            env = Path(tmp) / "env"
            env.touch()
            policy = Path(tmp) / "policy.json"
            policy.write_text(json.dumps([
                dict(host="node", tag="config", max_age_hours=30, apps=["api"]),
                dict(host="other", tag="mysql", max_age_hours=30, apps=["web"])]))
            with patch.dict(collect.__globals__, {"RESTIC_ENV": str(env)}), \
                    patch.dict(os.environ, BACKUP_POLICY=str(policy)), \
                    patch("subprocess.run") as proc:
                proc.return_value.returncode = 0
                proc.return_value.stdout = json.dumps([
                    dict(hostname="other", tags=["mysql"], time="2025-01-01T00:00:00Z")])
                item = collect("api")
                self.assertFalse(item.ok)
                self.assertIn("node/config", item.summary)
                self.assertFalse(collect("unknown").ok)
