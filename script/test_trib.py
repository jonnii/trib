import os
from pathlib import Path
import subprocess
import tempfile
import unittest


class LauncherTest(unittest.TestCase):
    def test_shared_build_and_expiry(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            repo = root / "repo"
            other = root / "other"
            launcher = Path(__file__).resolve().with_name("trib")
            env = dict(os.environ, XDG_CACHE_HOME=tmp, PATH=tmp + ":" + os.environ["PATH"])

            def git(*args):
                return subprocess.check_output(["git", "-C", root, *args], text=True).strip()

            git("init", "-q", str(repo))
            git("-C", str(repo), "-c", "user.name=test", "-c", "user.email=test@example.org",
                "commit", "-qm", "base", "--allow-empty")
            version = git("-C", str(repo), "rev-parse", "HEAD")
            git("-C", str(repo), "worktree", "add", "-q", "--detach", str(other))
            go = root / "go"
            go.write_text("""#!/bin/sh
set -eu
if [ "$1" = env ]; then echo "$XDG_CACHE_HOME/go-build"; exit; fi
echo build >> "$XDG_CACHE_HOME/builds"
while [ "$1" != -o ]; do shift; done
printf '#!/bin/sh\nexec test-adapter "$@"\n' > "$2/trib"
printf '#!/bin/sh\necho "$1"\n' > "$2/test-adapter"
chmod +x "$2"/*
""")
            go.chmod(0o755)
            cache = root / "trib/bin"
            old = cache / ("a" * 40)
            old.mkdir(parents=True)
            os.utime(old, (1, 1))
            calls = [subprocess.Popen([launcher, "hello"], cwd=wd, env=env,
                                      stdout=subprocess.PIPE, text=True) for wd in (repo, other)]
            for call in calls:
                self.assertEqual(call.communicate(timeout=15)[0], "hello\n")
                self.assertEqual(call.returncode, 0)
            self.assertFalse(old.exists())
            self.assertTrue((cache / version / "trib").exists())
            self.assertEqual((root / "builds").read_text(), "build\n")
            git("-C", str(repo), "config", "--local", "trib.goCacheGiB", "15")
            artifacts = root / "go-build"
            artifacts.mkdir()
            (artifacts / "README").write_text("This directory holds cached build artifacts from the Go build system.")
            subprocess.check_output([launcher, "run"], cwd=other, env=env)
            self.assertTrue((artifacts / ".trib-trim").exists())


class GoCacheTest(unittest.TestCase):
    def test_evict_only_cold_build_artifacts(self):
        import runpy
        trim = runpy.run_path(str(Path(__file__).with_name("trim-go-cache")))["trim"]
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            bucket = root / "aa"
            bucket.mkdir()
            old, warm, hot = [bucket / ("a" * 63 + digit + "-d") for digit in "123"]
            other = bucket / "unrelated"
            for file, stamp in [(old, 1), (warm, 2), (hot, 4), (other, 1)]:
                file.write_bytes(b"x")
                os.utime(file, (stamp, stamp))
            link = bucket / ("a" * 64 + "-d")
            link.symlink_to(other)
            trim(root, 2, 3)
            self.assertFalse(old.exists())
            self.assertTrue(warm.exists())
            trim(root, 0, 3)
            self.assertFalse(warm.exists())
            self.assertTrue(hot.exists())
            self.assertTrue(link.is_symlink())
            self.assertTrue(other.exists())
