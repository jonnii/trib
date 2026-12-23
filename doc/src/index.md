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

    <samp><b>$</b> git add greeting.txt
    <b>$</b> trib commit -m "Check the greeting"
    &#8203;
    fast: checking staged files
      <strong>pass</strong>  greeting     run 1ms
    &#8203;
    [main 0bec903] Check the greeting
     1 file changed, 1 insertion(+)</samp>

=== "Verify"

    <samp><b>$</b> trib run -local
    &#8203;
    fast: verifying 0bec9038 (no tag yet)
      <strong>skip</strong>  greeting     already passed,
                      evidence in 0bec9038
    &#8203;
    moved confidence/fast to 0bec9038</samp>

=== "Status"

    <samp><b>$</b> trib status -local
    &#8203;
    main is at 0bec9038 Check the greeting
    &#8203;
    fast: <strong>up to date</strong>, tag at 0bec9038</samp>

</div>
</div>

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
