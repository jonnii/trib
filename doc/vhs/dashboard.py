"""Capture the real dashboard with a local bare remote and example branches."""

from pathlib import Path
import os
import subprocess
import tempfile

from playwright.sync_api import sync_playwright

here = Path(__file__).resolve().parent
assets = here.parent / "src/assets/demos"


def capture(root):
    subprocess.run(["go", "build", "-o", root / "trib", "./apps/trib"],
                   cwd=here.parents[1], check=True)
    repo = root / "shop"
    repo.mkdir()
    env = dict(PATH=f"{root}:{os.environ['PATH']}", HOME=str(root),
               GIT_CONFIG_NOSYSTEM="1", GIT_CONFIG_GLOBAL=os.devnull)

    def run(*args):
        subprocess.run(args, cwd=repo, env=env, check=True, timeout=20,
                       stdout=subprocess.DEVNULL)

    run("git", "init", "-q", "-b", "main")
    run("git", "config", "user.name", "Taylor")
    run("git", "config", "user.email", "taylor@example.com")
    (repo / "trib.yaml").write_text("""checks:
  lint: test -s trib.yaml
  test: test -s catalog.txt
  smoke: grep -q coffee catalog.txt
stages:
  - name: fast
    checks: [lint]
  - name: integration
    checks: [test]
  - name: smoke
    checks: [smoke]
""")
    (repo / "catalog.txt").write_text("coffee\n")
    run("git", "add", ".")
    run("git", "commit", "-qm", "Create the catalog")
    for name, stage in [("Add product photos", "smoke"), ("Show delivery dates", None),
                        ("Save cart between visits", "integration"), ("Apply discount codes", "fast")]:
        run("git", "commit", "-qm", name, "--allow-empty")
        if stage:
            run("git", "tag", f"confidence/{stage}")
    run("git", "clone", "-q", "--bare", ".", "../shop.git")
    run("git", "remote", "add", "origin", "../shop.git")
    for i, (branch, title) in enumerate([
        ("cart", "Edit quantities in the cart"), ("pickup", "Offer pickup at checkout"),
        ("stock", "Show low stock warnings"), ("search", "Search by product name"),
        ("orders", "Track orders by email"), ("returns", "Print return labels"),
        ("receipt", "Include tax on receipts"), ("address", "Save delivery addresses"),
    ]):
        run("git", "switch", "-qc", branch, "main")
        run("git", "config", "user.name", ["Taylor", "Sam", "Avery"][i % 3])
        (repo / branch).write_text(title + "\n")
        run("git", "add", branch)
        run("git", "commit", "-qm", title)
        if i < 4:
            run("trib", "land", "-no-wait")
        else:
            run("git", "push", "-q", "origin", branch)
    run("git", "switch", "-q", "main")
    assets.mkdir(parents=True, exist_ok=True)
    with subprocess.Popen(["trib", "serve", "-addr", "127.0.0.1:0"], cwd=repo,
                          env=env, stdout=subprocess.PIPE, text=True) as server:
        try:
            url = server.stdout.readline().split()[-1]
            with sync_playwright() as playwright:
                browser = playwright.chromium.launch()
                for name, show, scheme in [("queue", "line", "light"), ("stages", "main", "dark")]:
                    page = browser.new_page(viewport={"width": 1200, "height": 580},
                                            device_scale_factor=1, color_scheme=scheme)
                    page.goto(f"{url}/?show={show}")
                    page.locator("#log .commit").first.wait_for(timeout=5000)
                    page.get_by_text("Apply discount codes", exact=True).first.wait_for()
                    page.screenshot(path=assets / f"{name}.png", full_page=True)
                    page.close()
                browser.close()
        finally:
            server.terminate()


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as tmp:
        capture(Path(tmp))
