"""Record real CLI sessions and capture trib serve in a disposable repository."""

import os
from pathlib import Path
import shutil
import subprocess
import tempfile

here = Path(__file__).resolve().parent
assets = here.parent / "src/assets/demos"


def record(root):
    subprocess.run(["go", "build", "-o", root / "trib", "./apps/trib"],
                   cwd=here.parents[1], check=True)
    repo = root / "shop"
    repo.mkdir()
    env = dict(PATH=f"{root}:{os.environ['PATH']}", HOME=str(root), LANG="C.UTF-8",
               GIT_CONFIG_NOSYSTEM="1", GIT_CONFIG_GLOBAL=os.devnull)

    def run(*args):
        subprocess.run(args, cwd=repo, env=env, check=True, timeout=90)

    run("git", "init", "-q", "-b", "main")
    run("git", "config", "user.name", "Taylor")
    run("git", "config", "user.email", "taylor@example.com")
    example = (here.parent / "src/quickstart.md").read_text()
    config = example.split("cat > trib.yaml <<'EOF'\n")[1].split("\nEOF\n")[0]
    (repo / "trib.yaml").write_text(config + "\n")
    run("git", "add", "trib.yaml")
    run("git", "commit", "-qm", "Configure trib")

    assets.mkdir(parents=True, exist_ok=True)
    for scene in ("commit", "verify", "repair"):
        if scene == "repair":
            run("git", "switch", "-qc", "greeting", "main~1")
        tape = root / f"{scene}.tape"
        tape.write_text(f'Output "{scene}.mp4"\n' + (here / "setup.tape").read_text()
                        + (here / f"{scene}.tape").read_text())
        run("vhs", "validate", tape)
        run("vhs", "-q", tape)
        run("git", "grep", "-q", "^hello$", "HEAD", "--", "greeting.txt")
        run("git", "diff", "--exit-code", "HEAD")
        for ext in ("mp4", "png"):
            shutil.move(repo / f"{scene}.{ext}", assets / f"{scene}.{ext}")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as tmp:
        record(Path(tmp))
