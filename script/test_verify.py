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
