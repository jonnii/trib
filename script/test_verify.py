import contextlib
import io
import json
from pathlib import Path
import runpy
import tempfile
import unittest
from types import SimpleNamespace
from unittest.mock import patch


class ReviewTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.args = SimpleNamespace(directory=Path(tmp.name) / "new",
                                    baseline=Path(tmp.name) / "old", stage="production")
        for path, sha, elapsed in [(self.args.directory, "b", 12), (self.args.baseline, "a", 10)]:
            path.mkdir()
            data = dict(commit=sha, started="today", seeds=[1], cpu="cpu", go="go",
                        ns_per_op={"replay": [elapsed, elapsed, 100]})
            (path / "report.json").write_text(json.dumps(data))
        self.review = runpy.run_path(str(Path(__file__).with_name("verify")))["review"]

    def preview(self, running, target):
        output = io.StringIO()
        manifest = json.dumps({"from": running, "to": {"sha": target}})
        with patch("subprocess.check_output", return_value=manifest) as command:
            with contextlib.redirect_stdout(output):
                self.review(self.args)
            command.assert_called_once_with(("script/trib", "promote", "-json", "production"), text=True)
        return output.getvalue()

    def test_medians(self):
        self.assertIn("replay +20.0%", self.preview("a", "b"))

    def test_changed_target(self):
        with self.assertRaisesRegex(SystemExit, "candidate"):
            self.preview("a", "c")

    def test_changed_environment(self):
        with self.assertRaisesRegex(SystemExit, "Baseline"):
            self.preview("c", "b")

    def test_fixed_git_costs(self):
        for path, processes, cpu in [(self.args.directory, 106, 109), (self.args.baseline, 100, 100)]:
            report = path / "report.json"
            data = json.loads(report.read_text())
            data["fixed_git"] = dict(seed=3, work={"events": 8}, processes=processes, cpu_ns=cpu)
            report.write_text(json.dumps(data))
        with patch.dict("os.environ", GITHUB_ACTIONS="true"):
            result = self.preview("a", "b")
        self.assertIn("::warning::Git processes +6.0% (possible regression)", result)
        self.assertIn("Git CPU +9.0%\n", result)
        data["fixed_git"]["work"]["events"] = 9
        report.write_text(json.dumps(data))
        result = self.preview("a", "b")
        self.assertIn("Skipping Git comparison", result)
        self.assertNotIn("possible regression", result)


class ProfileTest(unittest.TestCase):
    def setUp(self):
        self.costs = runpy.run_path(str(Path(__file__).with_name("verify")))["git_costs"]

    def test_costs_across_callers(self):
        result = self.costs("""=== RUN TestSimulation
git.profile 2 1m0.25s Repo.fetch<-(*Trib).sync fetch
git.profile 1 700µs fixture fetch
git.profile 3 9.5ms Repo.tree rev-parse
git.profile 1 0s fixture add
git.profile 2 3ns fixture init
""")
        self.assertEqual(result["processes"], 9)
        self.assertEqual(result["cpu_ns"], 60_260_200_003)
        self.assertEqual(result["commands"]["fetch"], dict(processes=3, cpu_ns=60_250_700_000))

    def test_invalid_costs(self):
        for log in ["PASS", "git.profile 2 1ms? fixture fetch"]:
            with self.assertRaises(ValueError):
                self.costs(log)
