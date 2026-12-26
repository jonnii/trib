"""Capture the real dashboard with a local bare remote and example branches."""

from pathlib import Path
import os
import subprocess
import tempfile

from playwright.sync_api import sync_playwright

here = Path(__file__).resolve().parent
assets = here.parent / "src/assets/demos"


def check_navigation(browser, url):
    """Exercise the river and inspector against the same example as the screenshots."""
    page = browser.new_page(viewport={"width": 1360, "height": 800})
    errors = []
    page.on("pageerror", lambda error: errors.append(error))
    page.set_default_timeout(5000)
    page.goto(url)
    page.locator("#pane .piece").first.wait_for()
    before = page.locator("#find").bounding_box()
    page.locator("#log .label").last.click()
    page.locator("#rows .labels").first.wait_for()
    assert page.locator("#find").bounding_box()["width"] == before["width"]
    page.keyboard.press("Escape")
    page.keyboard.press("/")
    assert page.locator("#find").evaluate("n => n === document.activeElement")
    page.keyboard.type("pickup")
    page.locator("#list .piece").first.wait_for()
    page.keyboard.press("Escape")
    page.locator("#key summary").click()
    page.locator("#key li").first.wait_for()
    page.locator("#me").select_option("Sam")
    page.locator("#dots .mine").first.wait_for(state="attached")
    page.locator("#me").select_option("")
    page.set_viewport_size({"width": 360, "height": 720})
    band = page.locator('.band[data-show="line"]')
    band.focus()
    page.keyboard.press("ArrowRight")
    page.locator("#tip").wait_for()
    page.keyboard.press("Enter")
    page.locator("#pane.sheet .piece[open] [data-track]").click()
    page.keyboard.press("Escape")
    page.locator("#tracking [data-show]").wait_for()
    assert page.evaluate("document.documentElement.scrollWidth <= innerWidth")
    page.reload()
    page.locator("#tracking [data-show]").click()
    page.locator("#pane.sheet .piece[open]").wait_for()
    page.locator("#close").click()
    assert not errors, errors
    page.close()


def save(name, scheme):
    """Dark pictures sit beside the light ones, and pages.py shows whichever fits the reader."""
    return assets / f"{name}{'-dark' if scheme == 'dark' else ''}.png"


def capture_examples(browser, url, scheme):
    """Use the dashboard's own sample reports for what a small repository doesn't have."""
    page = browser.new_page(viewport={"width": 1190, "height": 1000}, device_scale_factor=2)
    page.set_default_timeout(5000)
    pane = page.locator("#pane")

    def show(state, at=""):
        page.goto(f"{url}/components/whole.html?state={state}&theme={scheme}{at and '&at=' + at}")
        page.locator("#log .commit").first.wait_for()

    def part(name):
        """Take what is open beside the river, without the rest of the page."""
        page.mouse.move(0, 0)
        page.evaluate("scrollTo(0, 0)")  # or the box is off by how far pressing has scrolled
        box = pane.bounding_box()
        page.screenshot(path=save(name, scheme), full_page=True, clip={
            "x": box["x"] - 16, "y": box["y"] - 16,
            "width": box["width"] + 32, "height": box["height"] + 32})

    show("busy")
    page.locator("#asks .line").first.wait_for()
    page.locator("#list").get_by_text("Remember recent searches").first.wait_for()
    page.screenshot(path=save("review", scheme), scale="css")

    # The first picture that visitors of the site see.
    page.set_viewport_size({"width": 1440, "height": 900})
    page.screenshot(path=save("dashboard", scheme))
    page.set_viewport_size({"width": 1190, "height": 1600})  # a part can be no taller than this

    page.locator('.band[data-show="back"]').click()
    pane.get_by_text("Read stock from the new API").click()
    pane.get_by_text("Output", exact=True).click()
    pane.get_by_text("got 3, want 4").wait_for()
    part("failure")

    for name, at, text in [("tests", "tests", "Muted"), ("workers", "workers", "Workers"),
                           ("releases", "releases/production", "Releases to production")]:
        show("fourWorkers", at)
        pane.get_by_text(text).first.wait_for()
        part(name)

    show("healthy")
    page.locator("#offers [data-promote]").first.click()
    pane.get_by_text("View diff", exact=True).wait_for()
    part("promotion")
    page.close()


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
            run("trib", "land")
        else:
            run("git", "push", "-q", "origin", branch)
    run("git", "switch", "-q", "main")
    assets.mkdir(parents=True, exist_ok=True)
    with subprocess.Popen(["trib", "serve", "-addr", "127.0.0.1:0"], cwd=repo,
                          env=env, stdout=subprocess.PIPE, text=True) as server:
        try:
            url = server.stdout.readline().split()[-1]
            with sync_playwright() as playwright:
                browser = playwright.chromium.launch(
                    executable_path=os.environ.get("CHROMIUM"))  # or the one that playwright installed
                check_navigation(browser, url)
                for scheme in ["light", "dark"]:
                    capture_examples(browser, url, scheme)
                    page = browser.new_page(viewport={"width": 1190, "height": 625},
                                            color_scheme=scheme)
                    for name, path in [("queue", "queued"), ("stages", "history")]:
                        page.goto(f"{url}/{path}")
                        page.get_by_text("Apply discount codes", exact=True).first.wait_for(timeout=5000)
                        page.screenshot(path=save(name, scheme), full_page=True)
                    page.close()
                browser.close()
        finally:
            server.terminate()


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as tmp:
        capture(Path(tmp))
