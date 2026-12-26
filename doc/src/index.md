---
title: Agent-first CI and merge queue
description: CI and a merge queue made for coding agents. They check their work, hand it over and move on. TRIB reuses the checks they ran and lands the work. You host it yourself.
hide: [navigation, toc]
---

<div class="intro" markdown>
<div markdown>

<span class="kicker">For Git, on your own machines</span>

# Agent-first CI <br><span>and merge queue.</span>

Your coding agents check their work, hand it over and start on the next thing. TRIB reuses the checks they already ran and lands their branches together. What fails goes back with what the agent needs to fix it.

[Try it locally →](quickstart.md){ .md-button .md-button--primary }
[Why TRIB?](why.md){ .md-button }

```sh
go install github.com/jonnii/trib@latest
```

</div>
<div class="compare" markdown>

<p class="scene">Three agents finish at once. Each has already run all four checks.</p>
<div class="way usual">
<p><strong>12</strong> check runs<br><span>Every merge runs every check again</span></p>
<table class="runs">
  <tr><td></td><th scope="col">Web</th><th scope="col">API</th><th scope="col">Mobile</th><th scope="col">Checkout</th></tr>
  <tr><th scope="row">Agent 1</th><td class="run">run</td><td class="run">run</td><td class="run">run</td><td class="run">run</td></tr>
  <tr><th scope="row">Agent 2</th><td class="run">run</td><td class="run">run</td><td class="run">run</td><td class="run">run</td></tr>
  <tr><th scope="row">Agent 3</th><td class="run">run</td><td class="run">run</td><td class="run">run</td><td class="run">run</td></tr>
</table>
</div>
<div class="way trib">
<p><strong>1</strong> check run<br><span>TRIB reuses what passed and lands all three together</span></p>
<table class="runs">
  <tr><td></td><th scope="col">Web</th><th scope="col">API</th><th scope="col">Mobile</th><th scope="col">Checkout</th></tr>
  <tr><th scope="row">All three</th><td class="reused">✓ reused</td><td class="reused">✓ reused</td><td class="reused">✓ reused</td><td class="run">run</td></tr>
</table>
</div>

<div class="how" markdown>
We landed this example with TRIB, and one check ran. Web, API and mobile each [name the files they need](checks.md#checking-only-what-a-change-affects). Checkout covers the whole project, so it runs once on the combined result.
</div>

</div>
</div>

<section class="show" markdown>
<div markdown>

## Agents run it, start to finish

An agent commits with proof that the checks passed, hands over its branch and goes on. If the work comes back, one command says what failed and how to reproduce it.

Any agent that can use a shell can do this. `trib init` adds a [skill](agents.md) that Claude Code, Codex, Gemini CLI and GitHub Copilot can read.

[Coding agents →](agents.md)

</div>
<div class="terminal session" markdown>

```console
$ trib commit -m "Round totals in the cart"
  skip  api          already passed here
  pass  web          run 1ms
  pass  checkout     run 1ms

$ trib land
handed over cart-totals, to land on main
No need to wait. Go on with what comes next.

$ trib explain
HANDED BACK: Read stock from the new API
  api, checkout failed once merged with main
  to reproduce it:
    git switch stock-api
    git merge origin/main
    test -s api/app
  Mend it there, then run trib commit
  and trib land.
```

</div>
</section>

<section class="wide" markdown>

## You see what needs you

What your agents have in progress, queued, landing and live is on one page. **Needs attention** starts with the review that holds up the most work.

[![The TRIB dashboard: work flows down a river from in progress to production. Needs attention asks for a review that two more changes wait for.](assets/demos/dashboard.png)](assets/demos/dashboard.png)

</section>

<section class="show" markdown>
<div markdown>

## A bad change doesn’t stop the rest

If branches fail together, TRIB tries smaller groups and lands what passes. The branch that failed comes back with the output, so its agent can fix it.

[Recover from failures →](recovery.md)

</div>

[![A branch that was handed back, with the failed test and its output. Another one conflicts with main.](assets/demos/failure.png)](assets/demos/failure.png)

</section>

<section class="show" markdown>
<div markdown>

## Know what a release changes

Before you promote, see each change, how it was checked and what is worth a look. TRIB remembers what ran in production and when.

[How releases work →](releasing.md)

</div>

[![The preview of a promotion to production, with five changes and two things worth a look](assets/demos/promotion.png)](assets/demos/promotion.png)

</section>

<section class="show" markdown>
<div markdown>

## Start with one check

You need Git and one command that tests your project. No server, account or remote. People and agents use the same commands.

[Your first verified commit →](quickstart.md)

</div>
<div class="terminal" markdown>

=== "Commit"

    <video controls muted playsinline preload="none" width="954" height="532" aria-label="Stage greeting.txt and commit it after the greeting check passes." poster="assets/demos/commit.png" src="assets/demos/commit.mp4"></video>

    Stage greeting.txt and commit it after the greeting check passes.

=== "Verify"

    <video controls muted playsinline preload="none" width="954" height="532" aria-label="Verify main using the evidence from the commit, then inspect the confidence tag." poster="assets/demos/verify.png" src="assets/demos/verify.mp4"></video>

    Verify main using the evidence from the commit, then inspect the confidence tag.

=== "Fix a failure"

    <video controls muted playsinline preload="none" width="954" height="532" aria-label="A clean check rejects goodbye. Replace it with hello, stage the fix and commit again." poster="assets/demos/repair.png" src="assets/demos/repair.mp4"></video>

    A clean check rejects goodbye. Replace it with hello, stage the fix and commit again.

</div>

</section>

<div class="topics" markdown>
<div markdown>

## [Checks and evidence →](checks.md)

Choose the files each check needs and learn when TRIB can reuse a pass after a rebase.

</div>
<div markdown>

## [Merge queue →](landing.md)

Run a watcher, land a stack of branches and require review for changes to sensitive files.

</div>
<div markdown>

## [Coding agents →](agents.md)

Install the agent skill and use exit codes to decide when to retry, fix a check or wait.

</div>
<div markdown>

## [Releases →](releasing.md)

Follow a commit to staging and production, and deploy it with the tools you have.

</div>
<div markdown>

## [CLI reference →](cli.md)

Look up the commands and flags available on the main branch.

</div>
<div markdown>

## [Recover from failures →](recovery.md)

Find the commit that broke a check, reproduce the failure and get the fix onto main.

</div>
</div>
