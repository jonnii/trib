---
title: Self-hosted CI and merge queue for Git
hide: [navigation, toc]
---

<div class="intro" markdown>
<div markdown>

<span class="kicker">Self-hosted CI and merge queue for Git</span>

# More branches. <br><span>Fewer reruns.</span>

Your team and coding agents can hand off a branch and keep working. TRIB tests changes together on the latest `main`, reuses passing checks when their inputs match, and shows you what needs review.

[Try it locally →](quickstart.md){ .md-button .md-button--primary }
[Why TRIB?](why.md){ .md-button }

```sh
go install github.com/jonnii/trib@latest
```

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
</div>

<section class="dashboard" markdown>
<div markdown>

## Four branches, one test run

The cart, pickup, search and stock changes can land together. Each branch gets its own merge. If the batch fails, TRIB tries smaller groups to find the problem.

Select **Queued** in `trib serve` to see what will run together.

[Explore the dashboard →](monitoring.md)

</div>

[![TRIB dashboard showing four branches queued for the next run](assets/demos/queue.png)](assets/demos/queue.png)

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
