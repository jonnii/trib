"""Expose the repository guides and current CLI help as searchable pages."""

import re
import subprocess
from pathlib import Path

from markdown.extensions.toc import slugify
from mkdocs.plugins import event_priority
from mkdocs.structure.files import File

ROOT = Path(__file__).resolve().parents[1]


@event_priority(100)  # Register pages before llmstxt collects them.
def on_files(files, config):
    def add(name, content):
        files.append(File.generated(config, name + ".md", content=content))

    readme = (ROOT / "README.md").read_text()
    readme = readme.replace("](ADAPTERS.md", "](adapters.md")
    readme = readme.replace("](doc/src/", "](")
    readme = readme.replace("](SECURITY.md)", f"]({config.repo_url}/blob/main/SECURITY.md)")
    readme = readme.replace("](AGENTS.md)", f"]({config.repo_url}/blob/main/AGENTS.md)")
    readme = readme.replace("](doc/README.md)", f"]({config.repo_url}/blob/main/doc/README.md)")
    readme = readme.replace("](load/", f"]({config.repo_url}/blob/main/load/")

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
    hooks = "## Hooks"
    fixing = "## Fixing what broke"
    development = "## Trying the queue under load"

    guides = {
        "setup": "# Install and configure\n" + section("## Use", checks),
        "checks": "# Checks and evidence\n" + section(checks, landing),
        "landing": "# Landing and approvals\n" + section(landing, agents) + section(queue, stages),
        "agents": "# Coding agents\n" + section(agents, queue),
        "stages": "# Stages and promotion\n" + section(stages, monitoring),
        "monitoring": """# Monitoring

Run `trib serve` and open [the dashboard](http://127.0.0.1:7337/).
In this sample repository, select **Queued** to see the four branches
that can share the next run of the checks.

[![Four branches in the merge queue](assets/demos/queue.png)](assets/demos/queue.png)

Select **main** to compare stages. Here `integration` is one commit behind
and `smoke` is three behind. Select a stage label to inspect its history.

[![Stage labels along the commit history](assets/demos/stages.png)](assets/demos/stages.png)

""" + section(monitoring, recovery),
        "recovery": "# Recover from failures\n" + section(recovery, hooks) + section(fixing, development),
        "hooks": "# Hooks\n" + section(hooks, fixing).replace("\n## Hooks\n", "", 1),
        "development": "# Developing TRIB\n" + section(development),
    }
    # The README links to its own headings, which end up on several pages.
    pages = {
        slugify(heading, "-"): name
        for name, content in guides.items()
        for heading in re.findall(r"^#{2,} (.+)$", content, re.M)
    }

    pages["hooks"] = "hooks"  # that page's title has replaced the heading

    def link(match):
        page = pages.get(match[1])
        return f"]({page}.md#{match[1]})" if page else match[0]

    for name, content in guides.items():
        add(name, re.sub(r"\]\(#([^)]+)\)", link, content))

    adapters = (ROOT / "ADAPTERS.md").read_text()
    adapters = adapters.replace("](doc/src/", "](")
    adapters = re.sub(r"\]\(README\.md#([^)]+)\)", link, adapters)
    add("adapters", adapters)

    help_text = subprocess.check_output(["go", "run", "./apps/trib", "help"], cwd=ROOT, text=True)
    add("cli", f"# CLI commands\n\nOutput of `trib help` from this checkout.\n\n```text\n{help_text}\n```")


def on_page_markdown(markdown, **_):
    """Put the dark picture beside each light one. site.css shows the one that fits."""
    def both(match):
        light, name = match[0], match[2]
        if not (ROOT / f"doc/src/{name}-dark.png").exists():
            return light
        return light + light.replace(f"{name}.png", f"{name}-dark.png")

    return re.sub(r"\[!\[([^\]]*)\]\((assets/demos/\w+)\.png\)\]\(\2\.png\)", both, markdown)
