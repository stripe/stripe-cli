import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest


class PluginNotificationsTest(unittest.TestCase):
    def setUp(self):
        self.scratch = tempfile.TemporaryDirectory()
        self.addCleanup(self.scratch.cleanup)
        self.root = Path(self.scratch.name)
        self.results = self.root / "results.jsonl"
        self.events = self.root / "events.jsonl"
        curl = self.root / "curl"
        curl.write_text(
            f"#!{sys.executable}\n"
            "import json, os, sys\n"
            "body = json.loads(sys.argv[sys.argv.index('-d') + 1])\n"
            "with open(os.environ['EVENTS'], 'a') as dest:\n"
            "    dest.write(json.dumps(body) + '\\n')\n"
        )
        curl.chmod(0o755)

    def run_notifier(self, records=None, dryrun=""):
        if records is not None:
            self.results.write_text(
                "".join(json.dumps(record) + "\n" for record in records)
            )
        env = dict(
            os.environ,
            PATH=str(self.root) + os.pathsep + os.environ["PATH"],
            EVENTS=str(self.events),
            PAGERDUTY_INTEGRATION_KEY="example-routing-key",
            GH_RUN_URL="https://github.com/stripe/stripe-cli/actions/runs/123",
            DRYRUN=dryrun,
            SLACK_WEBHOOK_URL="",
        )
        result = subprocess.run(
            [
                sys.executable,
                str(Path(__file__).with_name("notify-plugin-canary.py")),
                str(self.results),
            ],
            env=env,
            capture_output=True,
            text=True,
        )
        self.assertNotIn("example-routing-key", result.stdout + result.stderr)
        events = (
            [json.loads(line) for line in self.events.read_text().splitlines()]
            if self.events.exists()
            else []
        )
        return result, events

    def test_delivers_every_result_despite_failure_exit(self):
        result, events = self.run_notifier(
            [
                {"version": "0.52.1", "result": "failure"},
                {"version": "0.52.2", "result": "success"},
                {"version": "0.52.3", "result": "failure"},
            ]
        )
        self.assertEqual(result.returncode, 1)
        self.assertEqual(
            [e["event_action"] for e in events], ["trigger", "resolve", "trigger"]
        )
        self.assertEqual(
            [e["dedup_key"] for e in events],
            [f"plugin-canary-projects-0.52.{n}" for n in (1, 2, 3)],
        )
        self.assertEqual(
            [e["payload"]["severity"] for e in events], ["warning", "info", "warning"]
        )

    def test_success_and_prerelease_versions(self):
        result, events = self.run_notifier(
            [{"version": "0.53.0-rc.1+build.2", "result": "success"}]
        )
        self.assertEqual(result.returncode, 0)
        self.assertEqual(events[0]["event_action"], "resolve")
        self.assertEqual(
            events[0]["dedup_key"], "plugin-canary-projects-0.53.0-rc.1+build.2"
        )

    def test_dispatch_dryrun_suppresses_all_network(self):
        result, events = self.run_notifier(
            [
                {"version": "0.52.1", "result": "failure"},
                {"version": "0.52.2", "result": "success"},
            ],
            dryrun="true",
        )
        self.assertEqual(result.returncode, 1)
        self.assertEqual(events, [])
        self.assertIn("action:    trigger", result.stdout)
        self.assertIn("action:    resolve", result.stdout)

    def test_missing_and_empty_results_do_not_resolve(self):
        for records in (None, []):
            with self.subTest(records=records):
                result, events = self.run_notifier(records)
                self.assertEqual(result.returncode, 0)
                self.assertEqual(events, [])

    def test_rejects_invalid_data_before_any_delivery(self):
        valid = {"version": "0.52.1", "result": "success"}
        invalid = [
            {"version": "$(touch injected)", "result": "failure"},
            {"version": '0.52.2"; exit 0', "result": "success"},
            {"version": "0.52.2", "result": "cancelled"},
            {"version": "0.52.2", "result": "skipped"},
            {"version": "0.52.2", "result": "success", "command": "echo injected"},
            {"version": ["0.52.2"], "result": "failure"},
            valid,
        ]
        for record in invalid:
            with self.subTest(record=record):
                result, events = self.run_notifier([valid, record])
                self.assertEqual(result.returncode, 1)
                self.assertEqual(events, [])

    def test_rejects_truncated_oversized_and_excess_results(self):
        for data in (
            '{"version":',
            "x" * 65537,
            "\n".join(
                json.dumps({"version": f"0.52.{n}", "result": "success"})
                for n in range(11)
            ),
        ):
            with self.subTest(size=len(data)):
                self.results.write_text(data)
                result, events = self.run_notifier()
                self.assertEqual(result.returncode, 1)
                self.assertEqual(events, [])

    def test_rejects_symlink(self):
        target = self.root / "other"
        target.write_text('{"version":"0.52.1","result":"success"}\n')
        self.results.symlink_to(target)
        result, events = self.run_notifier()
        self.assertEqual(result.returncode, 1)
        self.assertEqual(events, [])


if __name__ == "__main__":
    unittest.main()
