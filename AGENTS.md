# Working on TRIB

## Choose a worktree before editing

Check for Stackit with `command -v stackit`. When available, use a Stackit
worktree per independent task. Reuse the one assigned to the task if it
already exists. Keep related branches in the same worktree.

For a new stack, start from a clean checkout of `main`. If Stackit has yet
to be initialized in this clone, run `stackit init --trunk main --no-interactive`
once. Replace the example names below with names for your task.

```sh
stackit worktree create queue-fix --no-open --no-interactive &&
cd "$(stackit worktree open queue-fix)" &&
stackit create fix/queue-order --no-interactive
```

Leave the anchor branch clean. Run `stackit create` before editing so it
creates a branch without committing staged changes. For a dependent change,
commit the parent with TRIB first, then create another branch from it.
Use `stackit log` to check the stack.

If Stackit is unavailable, prefer a plain Git worktree, for example
`git worktree add -b fix/queue-order ../trib-queue-fix main`. In a dedicated
cloud environment with an isolated checkout, working directly on a task
branch there is fine. Leave other agents' checkouts and changes alone.

## Ship small changes

Run `script/trib status` before starting. Check for work on the same files.
Split a feature where each step can safely run in production by itself.
Land ready work by default without asking for separate confirmation. Honor
requests to hold work or leave it for review. Follow required review and
deployment steps.

Submit each ready branch with `script/trib land`, starting at the
bottom of the stack. Once TRIB accepts the request, immediately
create the next branch with Stackit and continue working. Submit a ready child
even while its parent is queued or checking. TRIB lands the parent first.

While editing and testing, leave the queue to TRIB. Don't poll status, watch
other branches or restack just because main advanced. Check sooner if TRIB
reports a problem or the next step depends on a landing or deployment.

Before reporting results, check `stackit log` and `script/trib reconcile` once.
Use `script/trib status` if the installed version lacks `reconcile`.
Distinguish queued work from landed work. If a parent is handed back,
fix it, restack its descendants with Stackit, resolve conflicts, check the
resulting trees and resubmit changed tips in order. Use a separate worktree
for independent work.

For changes to the client and watcher protocol, ship the watcher first.
Verify the deployed watcher and exercise the new behavior before submitting
a dependent client change. Passing fast checks updates `script/trib` before
the hosted watcher is deployed.

## Announce the work

As soon as you are on the task branch and know the scope, announce it
before editing, regardless of how you created the branch. For example,

```sh
script/trib start "Fix queue ordering"
```

The announcement clears when the branch lands. If you abandon the work,
run `script/trib drop` on that branch.

## Use TRIB to build TRIB

Use `script/trib` for this repository's development workflow. It builds the
CLI from `confidence/fast`, falling back to HEAD if the tag is absent.
See [the TRIB skill](skills/trib/SKILL.md) for retries, review and recovery.
Use `script/trib` wherever the skill says `trib`. This project requires the
announcement that the general skill describes as optional.

- Stage only your changes with `git add`, then run
  `script/trib commit -wait 90s -m "Describe the change"` to check and commit
  them with evidence. Use this for follow-up commits too.
- Before submitting, check that every ancestor is ready and in scope.
  Landing a branch can include unsubmitted ancestors. Use
  `script/trib land -wait 90s` when you need to confirm the final result.
  Never merge or push directly to main.
- `script/trib land` pushes the task branch and a request to land it. Where only
  branches can be pushed, as in cloud sessions, the request is a branch under
  `trib/requests/`. The maintainer allows that, also for agents that are told to
  push only to their own branch. Don't push there by hand.
- Use `script/trib explain` to investigate failures.
- Documents listed under `ignore` in `trib.yaml` need no checks or deployment.
  If you add any other file or folder at the top of the repository, add it to
  the watch paths of the staging service on Railway, or say that it is needed.

If TRIB lacks a capability you need, pause before working around it.
Check `script/trib help` and consider implementing and testing the feature
in TRIB first. If that would expand the task, flag the gap and explain
the proposed next step before proceeding.

## Change how the page looks

`trib serve` shows every part of its page with made-up data at `/components/`. Look at the part
there in light, dark and at phone width. When you add a part or a new state of one, add it to
`internal/server/web/components/components.js`, with its data in `samples.js` beside that.

`mise run test:page` opens the parts and the whole page in Chromium or Chrome, and fails with
what breaks the rules below. What it measures is in `components/design.js`, and `?check` in the
address shows the same on the page. `/components/whole.html?state=busy` is the whole page in one
of the states of `samples.js`. It also presses its way through that, see `components/taps.js`.
The page of trib host has the same styles, so it opens that too, with what is in
`internal/server/design/testdata`. The test brings its own font, which is a wide one, so it
measures the same on every machine.

What the page works out has small tests in `internal/server/*.test.mjs`. `node --test
internal/server/*.test.mjs` is the quickest way to run them. `test:page` runs them in the browser.

What people can look at, such as what is behind a dial, is a view with a file of its own in
`internal/server/web/views/` and a line in `views.js`, which says what a view has. Its steps for
`?press` have a file in `components/taps/`. `page.js` needs no change for a new one.

What several views draw goes in `internal/server/web/parts/`, a file for each part with its
styles beside it. A part draws what it is given and knows nothing about queues or promotions.

The design rests on four things. Sizes, gaps and colors are variables at the top of `page.css`;
use those instead of new numbers.

- **Contrast.** What people look for is large, bold or black, and what is said about it is small
  and gray. Color has a meaning: blue is what is queued or running, or can be pressed. What is
  done is gray, and what people use is black. The river’s lanes have four colors that mean nothing
  but whose work it is. Words are red only for what is
  broken now. What failed and is over has a red dot and plain words. Text has a contrast of at
  least 4.5:1, and what people can press or type in at least 3:1.
- **Repetition.** A line is a dot, a title, and below or beside it who and what happened, in
  every list. It takes one row where there is room, and two if somebody should read what it says.
  Draw it with `parts/line.js`. Only a promotion is a filled button.
  An event has an icon for its dot, which says what sort of thing happened. Work is always a dot,
  as in the river. Icons are in `parts/icon.js`, and the words beside one say the same as it.
- **Alignment.** Dots, text and times are at the same places in every list.
- **Positioning.** What belongs together is closer than what doesn't: `--near`, `--beside`,
  `--between`, `--around`, `--apart` and `--far`. The check finds gaps and colors without a name.

## Add a setting to trib.yaml

List it in `internal/config/settings.go`, and say there whether a version that doesn't know it
may go on without it. It may not if work could then land, or a stage pass, that shouldn't. If
it may, `trib.yaml` can use it here right away: name it under `optional`, and take it out of
there once production runs a version that knows it. If it may not, promote first.
