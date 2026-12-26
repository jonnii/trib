# Why TRIB?

When a team runs several coding agents in parallel, the work piles up at
the merge. A branch can pass its tests, wait for review, and find that
three other branches have changed `main` in the meantime. Which checks
still count? Whose work needs attention? What can you safely release?

TRIB is made for agents first. They hand off a branch with one command,
and so can you. A watcher you run checks the proposed merge, records the result in Git
and tells you when you need to step in.

## Spend CI time on what changed

Imagine two agents working on a shop. One changes the web app and
the other changes the API. Each runs `trib commit` before handing over its
branch. Both changes pass on their own.

The project has three checks. Two [declare their inputs](checks.md#checking-only-what-a-change-affects)
with `files`. The third tests checkout across the whole project.

| Check | Files it sees | What the queue does |
| --- | --- | --- |
| Web tests | `web/` | Reuses the web branch's pass |
| API tests | `api/` | Reuses the API branch's pass |
| Checkout | Entire project | Runs once with both changes together |

TRIB matches the files and command for each check.
A rebase can change a commit ID without changing those inputs. If both
sides depend on a shared schema, include it in both declarations so a
schema change invalidates both results.

You can see where each pass came from. Here's the result of running this
example in a test repository with a first stage called `fast`.

```text
$ trib evidence confidence/fast
7870ab22 Land web-work

fast
  web       passed in trib commit, as a06e5d74 says
  api       passed in trib commit, as 831c3ec7 says
  checkout  passed before landing
```

The queue can [test several branches together](landing.md#landing-work).
Each gets a merge commit. The combined result is what passed, so an
intermediate commit may have no pass of its own. If a batch fails, TRIB
tries smaller groups and hands back work that needs a fix.

## Keep agents working and focus review

An agent can run `trib land`, start the next branch and check the outcome
later with `trib reconcile`. If a branch comes back, `trib explain` gives
the agent the failure output and commands to reproduce it. The
[agent skill](agents.md) teaches this workflow.

With a forge adapter, you can [require approval](landing.md#asking-for-a-persons-approval)
for paths such as database migrations. In this sample dashboard, two
changes depend on the search box. Reviewing pull request #32 first
helps the rest of the stack move.

[![The shop dashboard shows two changes waiting on review of the search box, alongside work already being checked.](assets/demos/review.png)](assets/demos/review.png)

## Separate landing from releasing

Put fast checks first. They decide what can land. Run slower suites and
environment checks in later stages while the queue keeps moving.
`confidence/staging` marks what passed staging. `env/production` records
what TRIB last saw running in production.

Run `trib promote production` to see the difference before deploying.
In this example, staging passed, but the preview calls out a Dockerfile
change and a missing check result for one of the changes.

[![The production preview shows a verified candidate, the checks behind it and two items worth reviewing.](assets/demos/promotion.png)](assets/demos/promotion.png)

You can keep your deployment process or [connect a deploy adapter](stages.md#promoting)
to promote through TRIB.

## What you need to run

Start with [one check in a local repository](quickstart.md). To share a
queue, you need a Git remote with atomic pushes and a machine running
`trib watch -land` that can update `main`. The watcher can run checks
itself. Add [workers](monitoring.md#running-checks-on-other-machines)
when you need more capacity.

TRIB fits teams that trust everyone with push access. Evidence is unsigned,
and checks run code from the submitted branch. Review the
[trust model](https://github.com/jonnii/trib/blob/main/SECURITY.md) before
giving people or agents access. If you need independent verification of
every contributor's claims, a commit trailer alone can't provide it.

[Set up your project →](setup.md){ .md-button .md-button--primary }
