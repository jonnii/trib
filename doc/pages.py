"""Expose the repository guides and current CLI help as searchable pages."""

import subprocess
from pathlib import Path

from mkdocs.plugins import event_priority
from mkdocs.structure.files import File

ROOT = Path(__file__).resolve().parents[1]


@event_priority(100)  # Register pages before llmstxt collects them.
def on_files(files, config):
    def add(name, content):
        files.append(File.generated(config, name + ".md", content=content))

    readme = (ROOT / "README.md").read_text()
    readme = readme.replace("](ADAPTERS.md", "](adapters.md")
    readme = readme.replace("](doc/src/quickstart.md)", "](quickstart.md)")
    readme = readme.replace("](#asking-for", "](landing.md#asking-for")
    readme = readme.replace("](#what-stays-between-runs)", "](checks.md#what-stays-between-runs)")
    readme = readme.replace("](AGENTS.md)", f"]({config.repo_url}/blob/main/AGENTS.md)")
    readme = readme.replace("](doc/README.md)", f"]({config.repo_url}/blob/main/doc/README.md)")

    def section(start, end=None):
        first = readme.index("\n" + start + "\n")
        last = readme.index("\n" + end + "\n", first) if end else None
        return readme[first:last]

    checks = "## What stays between runs"
    landing = "## Showing what you work on"
    agents = "### From an agent"
    queue = "### In the queue"
    stages = "## Stages and environments"
    monitoring = "## Watching"
    recovery = "## Finding what broke"
    development = "## Trying the queue under load"

    add("setup", "# Install and configure\n" + section("## Use", checks))
    add("checks", "# Checks and evidence\n" + section(checks, landing))
    add("landing", "# Landing and approvals\n" + section(landing, agents) + section(queue, stages))
    add("agents", "# Coding agents\n" + section(agents, queue))
    add("stages", "# Stages and promotion\n" + section(stages, monitoring))
    add("monitoring", """# Monitoring

Run `trib serve` and open [the dashboard](http://127.0.0.1:7337/).
In this sample repository, select **In line** to see the four branches
that will share the next run of the checks.

[![Four branches in the merge queue](assets/demos/queue.png)](assets/demos/queue.png)

Select **main** to compare stages. Here `integration` is one commit behind
and `smoke` is three behind. Choose **Checks** to inspect a stage.

[![Stage labels along the commit history](assets/demos/stages.png)](assets/demos/stages.png)

""" + section(monitoring, recovery))
    add("recovery", "# Recover from failures\n" + section(recovery, development))
    add("development", "# Developing TRIB\n" + section(development))

    adapters = (ROOT / "ADAPTERS.md").read_text()
    for anchor, page in {
        "running-something-of-yours": "recovery",
        "from-an-agent": "agents",
        "asking-for-a-persons-approval": "landing",
        "promoting": "stages",
        "running-checks-on-other-machines": "monitoring",
    }.items():
        adapters = adapters.replace(f"README.md#{anchor}", f"{page}.md#{anchor}")
    add("adapters", adapters)

    help_text = subprocess.check_output(["go", "run", "./apps/trib", "help"], cwd=ROOT, text=True)
    add("cli", f"# CLI commands\n\nOutput of `trib help` from this checkout.\n\n```text\n{help_text}\n```")
