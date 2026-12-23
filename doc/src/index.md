---
title: TRIB documentation
hide: [navigation, toc]
---

<div class="intro" markdown>
<div markdown>

<span class="kicker">Self-hosted CI for Git</span>

# Check once. <br><span>Land together.</span>

TRIB records passing checks in each commit. When branches reach the merge queue, it runs only the checks the combined changes still need.

[Get started →](quickstart.md){ .md-button .md-button--primary }
[CLI reference](cli.md){ .md-button }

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

## Follow the merge queue

Each dot is a branch. Here, four branches are in progress and four are ready to share one run of the checks. Select **In line** in `trib serve` to see which changes will land together.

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

## [Stages and promotion →](stages.md)

Follow a commit from its first passing checks to staging and production.

</div>
<div markdown>

## [Monitoring →](monitoring.md)

See what's in line, which branches need attention and how long checks take.

</div>
<div markdown>

## [Recover from failures →](recovery.md)

Find the commit that broke a check, reproduce the failure and get the fix onto main.

</div>
</div>
