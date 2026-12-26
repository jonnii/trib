<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="doc/src/assets/logo-dark.svg">
    <img src="doc/src/assets/logo.svg" alt="trib" height="56">
  </picture>
</h1>

**Agent-first CI and merge queue for Git. You host it yourself.**

[Why TRIB?](https://jonnii.github.io/trib/why/) · [Quickstart](https://jonnii.github.io/trib/quickstart/) · [Documentation](https://jonnii.github.io/trib/) · [CLI reference](https://jonnii.github.io/trib/cli/)

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="doc/src/assets/demos/dashboard-dark.png">
  <img src="doc/src/assets/demos/dashboard.png" alt="The TRIB dashboard: work flows from in progress through the queue to production, and one review holds up two more changes">
</picture>

Your coding agents check their work, hand it over and start on the next thing.
TRIB lands it, or sends it back with what the agent needs to fix it.

Several agents finish at once. Each branch passes its tests. Will the
changes work together on the latest `main`?

TRIB tests the proposed merge. When the [inputs match](#checking-only-what-a-change-affects),
it can reuse a passing web check from one commit and an API check from
another, then run the integration test once on the combined files.
Each branch gets its own merge. If the batch fails, TRIB tries smaller
groups to isolate the problem so other work can land.

- **Agents keep working while CI runs.** They [hand over a branch](#landing-work) with
  `trib land` and start the next one. Exit codes and `trib explain` say what to do if
  work comes back, and `trib init` adds a [skill](#from-an-agent). TRIB tracks dependencies between
  [stacked branches](#landing-each-branch-separately).
- **See what needs a person.** The [dashboard](#seeing-whats-happening) shows
  which approvals block other changes, what failed and which workers are busy.
  Agents can read the same state with `trib status -json`.
- **Decide what to release.** Git tags record which commits passed each
  [stage](#stages-and-environments) and which ones are running. Preview the
  changes and their evidence with `trib promote production` before deploying.

TRIB uses its own [queue and checks](trib.yaml) to land changes to this repository.

## Use

[Try your first verified commit](doc/src/quickstart.md) without a remote or a server.

### Install the CLI

Use Go on Linux or macOS with Git 2.38 or newer.

```sh
go install github.com/jonnii/trib@latest
trib help
```

These docs follow `main`. The latest tagged release can have fewer commands.
To use the version documented here, run `go install github.com/jonnii/trib@main`.
Check `trib help` on the machines running the CLI and the watcher before
enabling new features.

### Configure your project

Run `trib init` in your repository. It drafts a `trib.yaml` from the commands
that GitHub Actions runs for changes. If it finds no usable checks, it looks
at mise tasks, package scripts, Go, Cargo and Make. It reports commands it
skipped and adds the [skill for coding agents](#from-an-agent) under
`.agents/skills/trib` and `.claude/skills/trib`. It leaves existing files
alone and commits nothing.

Review the draft. If TRIB found no checks, write `trib.yaml` yourself
and run `trib init` again to add the skill.
For example, a Go project can start with two checks in a stage called `fast`.

```yaml
checks:
  vet: go vet ./...
  test: go test ./...

stages:
  - name: fast
    checks: [vet, test]
```

Each check gets its own checkout of the staged files. It can't see unstaged
edits or your local `node_modules`. Have it install what it needs. TRIB can
[keep build output](#what-stays-between-runs) from that check's own earlier runs.

```sh
git add trib.yaml
# To share the agent skill, also stage both SKILL.md files before committing.
trib commit -m "Check changes with TRIB"
git log -1 --format=%B
```

Look for a `Trib-Evidence` line for each passing check. Get the configuration
onto `main` through your existing workflow before starting the watcher.

### Turn on the merge queue

Use a Git remote named `origin` that supports atomic pushes. In a dedicated
clone with permission to push to `main`, run `trib watch -land`. Leave it
running. Plain `trib watch` follows the stages without merging branches.

**Trust matters.** Anyone who can push can claim a check passed. Checks
execute repository code, including changes submitted to the queue. Read
[who TRIB trusts](SECURITY.md) and [how to isolate checks](#watching-from-a-server)
before connecting a shared repository. By default the watcher also
[deletes eligible remote branches](#branches-that-landed) an hour after landing.

From your own clone, start a branch and submit a change.

```sh
git switch -c update-catalog
trib start "Update the catalog"
# Edit the catalog and stage the change with git add.
trib commit -m "Update the catalog"
trib land
```

A successful `trib land` normally means **queued**. Keep working and run
`trib reconcile` when you need the result. Use `trib land -wait 90s` to
wait up to 90 seconds for a landing. If TRIB hands the branch back, run
`trib explain -only update-catalog` for the reason and steps to reproduce it.

Run `trib serve` in a clone and open [the dashboard](http://127.0.0.1:7337/),
or use `trib status` in the terminal. See [landing work](#landing-work) for
batching, approvals and retries.

### Projects using mise

If the project already has a task that checks everything, use `trib init -mise check`.
This picks the task directly, even when there are GitHub Actions workflows. It writes
the names you give it without running mise or checking that the tasks exist.

To split the work across workers, repeat `-mise`. For example, a Go project with a
web app and recorded demos can use

```sh
trib init -mise check:go -mise web:install,check:web -mise check:vhs
```

```yaml
checks:
  check-go:
    mise: check:go
  check-web:
    mise: ["web:install", "check:web"]
  check-vhs:
    mise: check:vhs
stages:
  - name: fast
    checks: [check-go, check-web, check-vhs]
```

A list runs in order in one checkout. The web check can use the packages installed
by its first task. If installation fails, the check stops there. Separate checks can
run at the same time, so avoid also running an aggregate task that repeats them.

Use either `mise` or `run` in a check. Use literal task names, with `run` for shell
commands or arguments. The usual `files` and `env` settings apply. Mise can set additional
variables from the checkout.

A `mise` check with `files` also gets mise's own configuration, lockfiles and task folders,
and version files such as `.node-version`, wherever they are in the repository. So upgrading
a tool or editing a task reruns it. List what else its tasks need, such as scripts in other
folders, `.env` files, or a `go.mod` or `package.json` that mise takes a version from.

A version such as `latest` or `26` can mean another release on each machine, and evidence
doesn't tell them apart. `trib commit` and `trib init` warn about those until you commit the
`mise.lock` that `mise lock` writes.

Install mise on each machine that runs checks. TRIB runs `mise run --force` for each
task so a kept checkout's timestamps cannot skip it. It sets
`MISE_TRUSTED_CONFIG_PATHS` to the checkout for those commands only. Review the
configuration as executable code. Update the watcher and clients before using
`checks.mise` in a shared repository.

### Running checks

Local `trib commit` and `trib run` processes share four check slots across
worktrees and repositories using the same user cache. Set `TRIB_LOCAL_JOBS`
consistently in your shells to change that limit. Each command also respects
`-jobs`, which defaults to its available CPUs. Watchers and hosted workers
have their own limits. Run `trib status` to see busy slots and waiting checks.

Each local check gets its own temporary directory and a default of at most
two CPUs for Go tools. TRIB removes scratch files when the check finishes
and clears leftovers when it reuses a slot. Before starting, it requires
10 GiB free or 10% of the volume, whichever is smaller, on the repository,
user cache and temporary volumes. Checks already running can still use space.

Concurrent commits in the same clone wait for equivalent checks to pass
before taking another slot. If the first check fails or stops, the waiting
commit runs its own check. Use `-clean` to run independently.

`trib commit` stops at the first failure, so that you can start on it, while the other
checks go on by themselves. Run the same command again to see how they did, and whether your
change is [why it failed](#failures-that-arent-yours). Checks that
passed on the same files in this repository aren't run again. With `-wait 90s` it also stops
waiting after that time, and the same command goes on waiting and then commits. Staging
something else, or Ctrl-C, stops the checks. So does nobody asking for half an hour.

If you don't want to run slow checks yourself, use plain `git commit`. The machine that
lands your work then runs them.

### Failures that aren't yours

A check that fails in `trib commit` runs again from nothing. If it passes then, that is a pass,
and the evidence says that it [failed first](#checks-that-failed-first). If it fails again, trib
runs it on the commit below, without your change:

```
  FAIL  test         run 3.01s, setup 29ms, queue 0s
        it fails without your change too, on 0fd8ddb7
nothing was committed, but your change isn't why test failed. Mend that first, or commit with
git commit, and trib land has the checks run again elsewhere
```

If it passes there, your change may be why, or the check may fail at random. So trib runs it up to
twice more with your change before it says that. One pass is enough: your work is committed, and
the evidence has `failed=2`. Otherwise you read how often it failed:

```
        it failed all 4 times with your change
```

If the check has [test reports](#naming-the-tests-that-failed), trib compares the tests one by one, and says if
`trib watch` has seen the same test fail at random before.

You see the failure at once, and the rest goes on by itself. Run the same command again for
the answer. It takes no longer if everything passes, and only what failed runs again.

- If your change adds the check or changes its command or files, there is nothing to compare with.
- trib compares the tests that failed if the check [has a report](#naming-the-tests-that-failed).
  Without one it compares whole checks, so a test that failed before can hide one that your change
  breaks.
- The commit below can be one of yours. trib says so if it isn't on main yet.

### Naming the tests that failed

trib only sees whether a check passes, unless it can read which tests ran. Most test tools can
write that down as a JUnit report. Say where it is:

```yaml
checks:
  test:
    run: go tool gotestsum --junitfile junit.xml ./...
    tests: junit.xml
```

Then trib names the tests that failed when it hands work back, in `trib commit`, `trib explain`,
`trib events` and hooks, and shows what those tests printed instead of the end of all output:

```
handed back: test (TestTotals) failed once merged with main at 5db743e8
```

- The path is from the top of the repository, and can be a pattern such as `reports/*.xml`. Have
  git ignore the reports. trib deletes old ones before each run.
- The exit status still says whether the check passed. If there is no report, or it can't be read,
  trib says so and goes by the output as before.
- Evidence doesn't depend on `tests`, so nothing runs again because you add it.
- pytest has `--junitxml=junit.xml`, Vitest `--reporter=junit --outputFile=junit.xml`, and node
  `--test-reporter=junit --test-reporter-destination=junit.xml`. Go needs
  [gotestsum](https://github.com/gotestyourself/gotestsum), and Jest needs jest-junit.
- An older `trib watch` needs
  [`optional: [checks.tests]`](#settings-that-an-older-trib-doesnt-know). Workers need the new
  version too.

`trib watch` also remembers each test for 14 days. `trib tests` says which ones need a look, and
so does Tests on the page:

```
$ trib tests
774 tests in 5 checks, last seen 4m10s ago
in 14 days 7 of 412 runs failed on files that also passed, which took 23m5s

fail at random, those that waste the most first
  TestCheckout  test  4 of 412 runs, which took 14m20s, last 1h35m0s ago on linux/amd64 for cart/total

got slower
  TestSearch  test  9.1s lately, 3.2s before

never run
  TestPrinter  test  skipped: needs a printer
```

- A test fails at random if it failed and then passed on the same files.
- A test got slower if its last few passes took at least half as long again as is usual for it, and
  over a second more. What a busy machine adds to all tests of the check doesn't count.
- The runs are those that `trib watch` and its workers did, not those of `trib commit`. A pass that
  landing takes over from a commit isn't one either.
- This is in the repository, at `refs/trib/tests/<branch>`. It can lag by up to 20 minutes, or by a
  minute after a test failed.

### Muting a test that fails at random

Until somebody mends it, such a test keeps handing back good work. You can have its failures not
count for a week:

```
$ trib tests mute TestCheckout -why "waits for a real clock, mended in cart/clock"
muting TestCheckout in test until Sat 2 Jan 14:20; it still runs, and trib tests shows how it does
$ trib tests unmute TestCheckout
```

- Only a test that `trib watch` saw fail and then pass on the same files can be muted, for 7 days
  at a time. Anyone who can push may do it, agents too. Muting it again starts a new week. trib
  never mutes one by itself.
- It counts at once, also for work in line, and in `trib commit` once the clone has fetched it.
  The parts of a muted test, such as `TestCheckout/empty`, are muted with it.
- A check that failed passes only if every test that failed is muted, and no other test that trib
  knows is missing from the report. So a panic that takes the other tests down still counts.
- The evidence says which tests that was, as `muted=`, and counts only while they are muted. Once
  the week is over, files that passed that way are checked again.
- trib can't see what a command does beside its tests. If it also cleans up or runs a linter,
  and that fails in the same run as a muted test, it isn't noticed. Give those a check of their own.
- `trib tests` says what is muted, by whom, why, and how many failures were let through.
  `trib events` has each of those. The mutes are on a branch, `trib/requests/@mute/main`, as a
  pause is, and [hotfixes](#hotfixes) go by them too.
- Tests on the page has the same: open a test and press "Mute for 7 days". It asks why. The page
  can't push, so it passes that on to `trib watch -page`, as with
  [promotions](#promoting), and who may promote there may mute.
- An older `trib watch` doesn't know mutes, so `trib tests mute` refuses until it is updated.

[![The Tests page: two muted tests, three that fail at random, one that got slower and two that never run](doc/src/assets/demos/tests.png)](doc/src/assets/demos/tests.png)

### Checks with parameters

A check can take parameters, so that one check serves as a quick look in one place and a
thorough one in another:

```yaml
checks:
  soak:
    run: ./soak --for "$budget"
    with: {budget: 5m}
  test: ./run-tests
stages:
  - name: fast
    checks: [test, { soak: { budget: 30s } }]
  - name: soak
    checks: [soak]
```

`with` lists all parameters and what they usually are. The command gets them as environment
variables. A stage or the rules for [hotfixes](#hotfixes) can set others where they use the
check, but only ones that `with` has, so a typo is an error.

The parameters are part of the command that evidence is about. So a pass with `30s` never
counts for `5m`, and neither does it the other way round, because trib can't know which of
them says more.

### Checks in containers

A check that needs its own software, such as a database or a compiler that the machine lacks, can
be a target in a Dockerfile. trib needs no setting for that, only a command:

```yaml
checks:
  test: docker build --target test .
```

```dockerfile
FROM golang:1.27.5@sha256:... AS tools
RUN apt-get update && apt-get install -y --no-install-recommends postgresql
WORKDIR /src

FROM tools AS test
COPY . .
RUN --mount=type=cache,target=/root/.cache/go-build go test ./...
```

- **The tools are part of the evidence.** The Dockerfile is one of the commit's files, so a change
  to it runs the check again, and is tried before it lands like any other change. Name the image
  by its digest, since trib can't see that a tag has moved. A check that declares its `files` has
  to include the Dockerfile and `.dockerignore`.
- **It stays fast.** BuildKit keeps the layers with the tools, and the cache mount keeps what your
  build tool knows. trib can't do that for it, as nothing in the container ends up in the checkout.
- **A pass can be an earlier one.** For the same files BuildKit repeats a pass without running
  anything, also when trib wants to check them [again from nothing](#what-stays-between-runs). It
  never repeats a failure. With `--no-cache-filter test` the check always runs, but then it doesn't
  get what the cache mount has either, so it is slower each time.
- Put `.git` in `.dockerignore`, or each new commit looks like a change.

Whoever may use Docker on a machine is as good as root there, and so are the checks. A
[worker](#running-checks-on-other-machines) that is a container itself usually can't start others,
for example on Railway. It can use a BuildKit on another machine, for which it needs no rights at
all. Put the client in the worker's image, and let checks see the address:

```dockerfile
FROM ghcr.io/jonnii/trib-worker:latest
COPY --from=moby/buildkit:v0.35.2 /usr/bin/buildctl /usr/local/bin/
ENV BUILDKIT_HOST=tcp://buildkit.example.org:1234 TRIB_ENV=BUILDKIT_HOST
```

```yaml
checks:
  test: >
    buildctl build --frontend dockerfile.v0 --local context=. --local dockerfile=.
    --opt target=test
```

Anyone who reaches that address can run what they like there, so give it
[TLS certificates](https://github.com/moby/buildkit#expose-buildkit-as-a-tcp-service) or keep it
on a private network.

## What stays between runs

A check's checkout stays on the machine for its next run. trib changes only the
files that differ, and leaves those that git ignores: `node_modules`, `target`,
compiled output. So build tools carry on from what they already know, at the same
path. On a Go project with 80 packages, a change to one of them takes 0.4s to check
instead of 9.4s. A check that throws its state away itself, such as one that starts
with `npm ci`, gains nothing.

Old files can mislead a check, so trib doesn't let them decide:

- If a check fails with files from an earlier run, it runs again from nothing, and
  that answer counts. If it passes, those files are deleted. `trib commit` shows you the
  first failure meanwhile, and [does the same for every failure](#failures-that-arent-yours).
- Files from a run that was interrupted, or of a different command, aren't used.
- `trib watch` checks the newest verified commit again from nothing once an hour, if
  there is a new one, even if it came with evidence. If a check fails there, `trib
  status` and the page say so. Until it passes on a newer commit it always runs from
  nothing, and evidence for it is ignored. Machines that have fetched that answer
  delete what they kept for the check. Change how often with `-clean-every`. It
  stops when there are checks to run that somebody waits for, and starts again after
  them, unless it was put off for that long already.
- The search for what broke, and the check of a revert, always start from nothing.

`trib times` shows those hourly runs as `clean`, so you can see what keeping files
saves. Add `-clean` to `trib commit`, `trib run` or `trib watch` to start from
nothing. The files are in `trib` in your user cache directory, usually `~/.cache`,
and are safe to delete while no check is running.

## Checking only what a change affects

By default, a change to any tracked file outside `ignore` changes the evidence key for
every file-based check. Use `files` to tell TRIB which inputs a check needs.

```yaml
checks:
  web:
    run: cd web && npm test
    files: [web, shared, package.json]
  api:
    run: make -C api test
    files: ["api/**", shared, "!api/docs"]
  links: ./check-links
```

Suppose two branches change `web` and `api` separately. If each has trusted evidence
for its own check and neither changed `shared`, TRIB can reuse both passes on the
merge. The `links` check sees the whole tree, so it needs a pass on the combined files.

Patterns are paths from the top of the repository. A directory stands for all that is in
it, `*` stays within one directory, and `**` goes through any number of them. `!` leaves
files out, and wins. With only those, the check gets everything else: `["!docs"]` is a
safe start, because it includes new files by itself. YAML needs quotes around a pattern
that starts with `!` or `*`.

### Files that never need a build

To let changes to documents through without running anything, list them once at the top of
`trib.yaml`:

```yaml
ignore: ["*.md", docs]
```

- No check gets those files, so a change to only them runs nothing. A check that does need
  some, such as one for links in documents, declares its own `files`, and those win.
- They need no deployment either. If an environment runs one commit, and all that landed
  since only changes ignored files, the newer commit counts as passed there as well. So
  nobody has to promote it. `env/staging` stays at the commit that really runs.
- The patterns are the same as for `files`, but without `!`. Leave out whatever ends up in
  what you build or deploy.

What deploys on every commit goes on doing that until you tell it not to. On Railway,
give the service watch paths for everything else, such as `/src/**` and `/package.json`.
Don't use ones with `!`: when we tried, Railway also skipped commits that changed code
together with a document.

The risk is a check that needs a file it doesn't declare, since a change to that file
could then break it unnoticed. trib limits that in four ways, which go for ignored files too:

- The check gets a checkout with only those files, and no history. If it needs another
  one, it normally fails the first time, on the machine of whoever declared it. The
  `.gitignore` and `.gitattributes` files that apply come along.
- If a pattern matches nothing, or nothing is left, the check gets all files, and trib
  says so.
- Some checks don't mind that a file is missing, such as one that looks for all files of
  a kind. The hourly check from nothing (see above) therefore gives every check all
  files. If one fails there, trib looks for the commit that broke it since the last time
  that went well, and names it in `trib status` and on the page.
- If such a check fails with all files but passes with those that it declares, trib stops
  using that declaration. The check gets all files, on every machine, until its `files`
  or what it ignores change.

So a miss of that kind can stay on main until the next hourly check, which only `trib
watch` does. Nothing is reverted or quarantined for it, because the last verified commit
may be broken as well. A check that depends on something outside the repository isn't
helped by any of this, with or without `files`.

The search for what broke skips commits that changed nothing the check gets to see. A
stage with an `environment` ignores `files`.

## Checks that hang

A check that never ends would keep everything behind it from landing. So `trib watch` stops
one in the first stage that takes three times as long as it usually does, but not before it
had 5 minutes. That counts as a failure. It gets a second try, like all of them, for twice the
usual time. The usual time is the middle one of the times it passed, so there is no limit until
it has passed three times.

You can set the limit, which then also counts in later stages and when you run checks yourself:

```yaml
checks:
  test:
    run: go test ./...
    limit: 20m
```

What stops the check is the signal `QUIT` at first. Go and Java programs answer that with what
each of their threads was doing, so the output usually shows where it hung. After 5 seconds
the rest is killed.

## Checks that couldn't tell

A check can fail for a reason that has nothing to do with the work: the database that it needs
is down, or the disk is full. If a check notices that, have it exit with status 75. That means
"I couldn't tell", and trib never counts it as a failure:

```yaml
checks:
  integration: |
    pg_isready -q -t 10 || { echo "the test database is down"; exit 75; }
    go test ./integration/...
```

- `trib commit` asks again twice, after 2 and 10 seconds. If there is still no answer, it commits
  nothing, says why, and exits with status 2, not 1.
- In the queue, another worker gets to try if there is one. After three tries the work is set aside
  and other work goes first. trib tries it again by itself, after longer and longer pauses of up to
  5 minutes, and as soon as that check passes for something else.
- trib hands the work back only if the check couldn't tell three more times, and passed for other
  work before each of those. Then something about the work keeps it from being checked, and the
  reason says so.
- If a check fails for the work and couldn't tell on main, nobody is blamed either.
- If another check fails, the work is handed back for that one.

The last lines that the check prints are the reason that people see, so say what is missing. Make
sure that the status gets through: `mise run` passes it on, but `make` always exits with 2. Older
versions of trib take 75 for a failure like any other, on the watcher and on workers.

## Work that trib gets no answer about

Sometimes a check can't even run, without saying so itself: a machine can't write one of the files, or trib itself runs into
an error. If trib has tried a piece of work by itself three times on the same commit and still can't
say whether it can land, it sets that work aside, and everything else goes first. Once the branch has
moved on, it gets one more try, and is handed back if there is no answer then either. The page has it
under "Set aside", with what went wrong.

If nothing else is in line, trib goes on trying, less and less often, as the machine may be why.

## What a check gets from your shell

Checks run with the environment of whoever starts them, so one can pass for you and fail
elsewhere. A check can say which variables it needs:

```yaml
checks:
  store:
    run: go test ./internal/store
    env: [TEST_DATABASE_URL]
```

Then it gets no others, except the usual ones, such as `PATH`, `HOME`, `TMPDIR`, the language,
and those for proxies and certificates. `env: []` means only those. A missing one normally
shows the first time, on the machine of whoever declared it. trib.yaml has names and no
values. Evidence doesn't cover the values, nor the versions of your tools.

Some tools save results per environment. Go runs a test again if a variable that it read has
changed, and tests that start programs read `PATH`. So if checks are slow every time, see
whether something gives each of your shells another `PATH`.

## Settings that an older trib doesn't know

`trib watch` reads `trib.yaml` from your main branch, and can be an older version than yours.
It refuses a file with a setting that it doesn't know, because it can't tell a typo from
something newer. Work that adds one is handed back, and says which. Either update what runs
`trib watch` first, or say that it can go without the setting until then:

```yaml
optional: [ignore]

ignore: ["*.md"]
```

- A setting of a check, a stage, an adapter or a hook has that in front, without the name of
  the check or stage: `checks.files`, `stages.notice`, `adapters.stacks`, `hooks.broken`.
- `trib status`, the page and `trib events` say what `trib watch` goes without. That ends by
  itself once it runs a version that knows the setting. `trib commit` says the same about the
  version that you run.
- Some settings can't be optional, such as `approval` and `adapters.forge`: work could land that
  should have waited. A version that knows them refuses a file that says otherwise. One that
  doesn't know them can't, so change `trib.yaml` with the version that the setting came with.
- A name in `optional` that the file doesn't set is refused, since it is probably a typo.
- This is about new settings, and not new values of one that is already known.
- Versions from before `optional` refuse any file that has it.

## Evidence

```
Trib-Evidence: test passed key=5f0c… run=3.2s on=linux/amd64
```

The key is a hash of the check's input files and command, including its
[parameters](#checks-with-parameters). Rewording, squashing and rebasing can
preserve that key. If the inputs or command change, TRIB needs a pass for
the new key. The key doesn't cover the machine or its tool versions, but the line says
[what kind of machine it was](#where-a-check-passed).

Evidence is trusted, not signed: whoever can push to the repository can claim a pass. For
everyone else, trib only believes it in work that it landed itself, with `trib land`. Commits that
got to main in another way have their checks run again, because a pull request from a stranger can
say anything in its messages. That is so for a pull request merged on GitHub, and for what you
push to main yourself.

If only people you trust can get something into main, their evidence can count however it got
there:

```yaml
evidence: anyone
```

An older trib counts all evidence, and needs [`optional: [evidence]`](#settings-that-an-older-trib-doesnt-know)
to accept that line. A repository without a remote, and `-local`, count all of it too.
[SECURITY.md](SECURITY.md) has who trib trusts with what.

### Where a check passed

`on` is the operating system and processor of the machine that ran the check. What passes on a
Mac can fail on Linux, so before work lands, and in later stages, trib only counts passes from the
platform that would run the check there: that of the workers that take it, or of the machine that
runs `trib watch` or `trib run`. Otherwise the check runs again.

If the answer of a check can't depend on that, say so, and a pass counts wherever it was:

```yaml
checks:
  format:
    run: test -z "$(gofmt -l .)"
    anywhere: true
```

- `trib evidence -stats` shows how often a check ran again only for this, and how long that took.
  Look there before you set `anywhere`, and set it first where it saves the most.
- If workers of several platforms take a check, a pass from any of those counts.
- `trib commit` skips a check that passed on any platform. Landing decides for itself.
- Evidence without `on`, from an older trib, counts as before.
- It says nothing about what is installed. A check can still pass on one Linux machine and fail on
  another, because of a missing tool for example. [Checks from nothing](#what-stays-between-runs)
  find that on the machines that decide, once the work has landed.
- An older `trib watch` doesn't know `anywhere`, and needs
  [`optional: [checks.anywhere]`](#settings-that-an-older-trib-doesnt-know) to accept it.

### Checks that failed first

```
Trib-Evidence: test passed key=5f0c… run=3.2s failed=2
```

`failed=2` says that the check failed twice before it passed on the same files, with the same
command. It still counts as a pass, and nothing is held up. But the check may not be reliable, or
it needed something that the machine didn't have at first.

- `trib times` lists which checks do it most, out of the last 50 times. The page has the same
  behind "Runs that landed".
- A check that did it 3 times in a week is under "Needs attention" on the page, until it hasn't
  for a day. What it printed is there too.
- The [hook](#hooks) `flaky` runs a program of yours when it happens.
- It counts tries of `trib commit`, landing, later stages, and checks from nothing. It
  leaves out environments, which can break and recover with the same commit in them.
- It misses some. If main moves between the two tries, the files aren't the same any more, and
  `trib watch` forgets failures when it restarts.

### Evidence that was wrong

A check can pass when it shouldn't, for example thanks to files from an earlier run. That shows
when `trib watch` [checks the commit again from nothing](#what-stays-between-runs) and it fails,
four times in a row.

A check that passes in one of those tries fails at random, and no commit is blamed for it. The
same goes if it fails each time but trib saw it fail and then pass on the same files before, or if
other tests fail each time. `trib status` and the page say so, and the evidence stays good.

From then on trib doesn't accept that evidence, on any machine that has fetched the answer. If the
same files come back later, with a revert for example, the check runs again from nothing. Once it
passes that way, the evidence counts again, so an outage doesn't spoil it for good.

- `trib events` and the page say that the evidence doesn't count any more, and `trib explain` has
  the output and how to reproduce it.
- The [hook](#hooks) `disproved` runs a program of yours when it happens.
- The commit keeps the confidence tags that it has, and can still be promoted. Look at
  `trib status` first.

### Where landing could reuse more evidence

`trib evidence -stats` looks at the last 100 complete landing runs on main.
Use it to find out which checks ran again and why.

```sh
trib evidence -stats -n 200 -since 24h
trib evidence -stats -without 'web/*.css' -without 'web/*.js'
trib evidence -stats -json
```

The estimate at the top uses the current checks, as on the page. Each reused pass
counts for the median time of that check, starting with its first measured run
in the sample. The table includes retired checks too. A batch counts once.
The times are worker time spent on successful checks recorded in landing commits.
Checks can run together, so use `trib bottlenecks` to estimate the wait.

- **Reused** means the landing has no new pass for that check. Checks explicitly
  skipped at landing are left out.
- **Missing** means at least one submitted tip had the same inputs and no tip
  had the matching evidence. Look for places to use `trib commit`. This moves
  work to commit time. The possible savings assume the same landings and inputs.
- **Main** means a single tip differed from the landing. **Batch** means the
  result differed from every tip in a batch. Changes on main can contribute to both.
- **Elsewhere** means it had only passed [on another platform](#where-a-check-passed).
- **Other** includes a check skipped on the submitted tip, a pass that ran again
  despite recorded evidence, or a key that can't be reproduced.

The agent table counts each submitted tip separately. It uses the first recorded
agent on the landing, or `unknown`, and looks for evidence in the tip's recent
history using the landing's check definitions. This includes inherited passes.
These counts describe the records and make no decision about which passes to trust.

For each changed check, the file list counts differences from the tip with
evidence that differed in the fewest input files. Several files can contribute
to one miss. `-without` estimates the most worker time you could save if **all**
the differences from any proven tip matched the given patterns. Patterns use
Go's `path.Match` on repository paths, so `*` stays within a directory.
This doesn't change the checks or establish that a file is safe to leave out.

### Would checking the predicted merge help?

`trib commit -shadow` uses the fetch for conflict warnings to predict which
inputs each first-stage check will see at landing. It runs the usual checks
on the staged files. It records input keys and the number of queued changes
affecting each check in separate `Trib-Shadow` trailers. These cannot satisfy
a check. This repository's `script/trib commit` enables sampling by default.
Use `-shadow=false` or `TRIB_SHADOW=0` to turn it off.

`trib evidence -stats` compares those keys with actual landings. It samples
passes recorded on submitted tips whose inputs still match the original
commit. Missing snapshots, conflicting merges and slow previews can leave
gaps. A preview uses a two-second budget and never waits on another check.

- `latest` merges the staged files onto the fetched target.
- `queue` merges waiting and checking requests in order before the staged files.
- `queue<4` keeps the original inputs if at least four requests changed what
  that check would see.

Only predictions that change the inputs would need an extra check. A match
means the predicted inputs were exactly the ones at landing. Extra agent time
uses the original tip's pass duration, including time for misses. Worker time
is the most that could be saved if those checks passed in time. Each rerun
counts once per policy, even if several tips matched. A known platform
mismatch rules out savings unless the check allows any platform. A match on an already
reused pass saves nothing more. These estimates cover completed landings and
exclude abandoned commits, failures and any change in queue timing.

### Showing the evidence to other tools

`trib evidence` lists each check that a commit had to pass, and what says that it did. It only
counts passes of that commit, or of the same files in an earlier one.

```sh
trib evidence env/production
trib evidence -in-toto env/production > evidence.jsonl
```

`-in-toto` prints an [in-toto](https://in-toto.io) statement for each pass, one per line, as a
[test result](https://github.com/in-toto/attestation/blob/main/spec/predicates/test-result.md)
about the git commit. The stage, the command and the evidence key are in the annotations. There
is no statement for a check without evidence, so whoever reads them has to know which checks to
expect.

The statements aren't signed. A signature says who exported them, and not that the checks really
ran. With [cosign](https://docs.sigstore.dev), a signed one is checked like this:

```sh
head -n 1 evidence.jsonl > statement.json
cosign attest-blob --key cosign.key --statement statement.json --bundle statement.bundle
cosign verify-blob-attestation --key cosign.pub --bundle statement.bundle \
  --type https://in-toto.io/attestation/test-result/v0.1 \
  --digestAlg gitCommit --digest "$(git rev-parse env/production^{commit})"
```

By default cosign also writes each signature to a public log. The statements have the commands
from trib.yaml in them, so read cosign's own documentation first if those are private.

## Showing what you work on

A branch shows up in `trib status` and on the page once it has been pushed with a commit
that main doesn't have. To show it from the first minute, before there is anything to push,
announce it from its branch:

```
$ git switch -c add-a-thing
$ trib start "Add a thing"
announced "Add a thing" on add-a-thing
```

The title stays with the branch as commits arrive, and becomes that of the landing, unless
`trib land -m` gives another. You don't have to announce anything: other branches show the
title of their newest commit, and land just the same.

Run `git log --first-parent --oneline main` to see one line per landing. Each merge uses
the change title as its subject. Its `Trib-Landed` trailer names the branch and submitted commit.

It is only an announcement. It reserves nothing, runs no checks and holds nothing up, so work
that comes to nothing does no harm:

- When it lands, it is gone from the list.
- After 2 hours without a new commit, it says for how long nothing has happened. After a day,
  it folds into one line with others like it, and after two weeks it is left out. Running
  `trib start` again with the same title says that you are still on it.
- `trib drop` clears it right away, and takes it out of the queue if it was handed over. The
  branch and its commits stay, and pushing another commit brings it back.

Starting or dropping work pushes any commits you have made and records the announcement
in a separate Git ref. Neither command adds a commit to your branch or changes what you
have staged. When you hand over the work, the landing request replaces the announcement.

The watcher lists `announcement-refs` in `trib status` when it understands these refs.
Upgrade the watcher first so announcements appear on the page. Older announcements
in branch history still work.

## Landing work

Run `trib watch -land` on one machine that can push to main. Then, from a branch
with finished work:

```
$ trib land
handed over add-a-thing, to land on main
next in the queue
```

Landing goes on by itself, so you don't have to wait. Go on with what comes next, on the same
branch or on one on top of it if it needs this work. If the work comes back, the next `trib commit`,
`trib start` or `trib land` in that clone says so, with the reason and where to mend it. To
wait for the answer, for up to that long, add `-wait`:

```
$ trib land -wait 90s
add-a-thing queued, 2 ahead, checking fix-login (3/5 passed), queued for 2s
checking add-a-thing merged with main, test running, checking for 1s
landed on main as 3f2a9c1e, 14s after it was handed over
```

While you wait, `trib land` names the branch being checked. Once your branch
is in the batch, it shows the individual checks. The clock updates in place
on a terminal. In a log, progress appears when the state changes and once a
minute while the queue or checks stay the same.

trib merges the work into the newest main, runs the checks that the result has no
evidence for, and pushes the merge. If main hasn't moved since you ran `trib
commit`, the files are the same, so nothing has to run again. If it has, that still goes
for checks whose own files didn't change.

While checks run for some work, other work whose checks all have evidence lands ahead of
it. That is only possible if checks declare their files, and only happens if the work
being checked will still need no other check on top of what went ahead. So nothing lands
on a pass that no longer holds, and nobody has to start over.

Work that is queued at the same time lands together, up to 64 branches on one run of
the checks. Each still gets a merge of its own. Set the ceiling with
`trib watch -land -batch 32`, or use `-batch 0` for no ceiling. The watcher can
still try smaller batches after failures. If the checks fail, trib tries half of
them, and so on until it has found the one to hand back. If the check that failed declares
its files, only work that changes some of those can be to blame, or work that changes
trib.yaml. The rest lands first, and doesn't wait for the search.
With multiple groups, the search can try those parts at the same time using
just the checks that failed. Before landing, the assembled work still has
to pass every required check on its own inputs.

Trying halves takes long if each half that is fine has to pass every check. So if a check
failed that usually takes at most 30 seconds, and a quarter of what the slowest one takes,
trib looks for the work to hand back with only that check. The rest then lands on one run of
all of them. With a check that compiles the code, such as `go vet`, this soon finds changes
that git merges but that don't compile together.

After handing something back that it found by trying halves, trib tries half as many at once
as had failed together. If one of those is bad too, it halves again, and each batch that
lands doubles it. A stack isn't cut there if the rest of it comes
next in line. The commits in between weren't checked by themselves: only the
last merge carries the evidence.

Keep building after submitting. When you finish, run `trib reconcile` to refresh the
queue once and see the current branch's committed tip and outstanding requests in
its history. Name local branches together, as in `trib reconcile base feature`, to
include their tips even after they land. A tip marked `landed` is already in the
target's history. An `unsubmitted` tip has no matching request on that branch.
The command prints reasons and next steps for blocked work. It leaves local branches
and files alone. Use `-json` for the same results as data.

If TRIB hands work back for a conflict or a failed check, a waiting
`trib land` prints why and exits with status 1. If you already moved on,
`trib reconcile` shows the result and `trib explain` gives the details. Fix the branch and run
`trib land` again: the branch keeps the place in line that it had, unless main was already broken
without it, because then what mends main has to go first. To have another go with the
same commits, for example because main was broken, run `trib land -again`. A check has to fail
twice before trib hands work back for it, so
that a flaky one rarely does.

Once a check has failed, nothing can land with it, so trib doesn't wait for the slow ones.
The others get 10 more seconds, or as long as it took until then if that is more, so that
you hear about whatever else fails as quickly. trib says which checks it stopped, since
those may fail too. For work that is checked by itself, a check that
usually takes under 30 seconds can go on for that long, if it is quicker than those that
failed. If it fails too, it is the one that trib runs on main, and it says so sooner.

The second try of work that failed by itself doesn't hold up the others. If the first one took
more than half a minute, the work waits beside the line, even if somebody put it first, and
what is behind it goes on. If the second try passes, the work is back in its place. It needs
its checks once more if something else landed meanwhile.

A [merge tool](ADAPTERS.md#merging) can settle some of the conflicts that git can't, before
work is handed back for them. There is none unless `trib.yaml` names one, and it runs on your
[workers](#running-checks-on-other-machines) if you have any.

If a check already fails on main without your work, it says so.

`trib land` pushes your branch and a request under `refs/trib/requests/<target>/<branch>`
together. It leaves your commits alone. The request points to a temporary commit whose
parent is the exact tip you submitted. Only that tip becomes the second parent of the
merge. The worker removes the request when it lands or is taken back.

You can go on with the branch after handing it over. The commits you handed over stay in
line, and count as a branch of their own below the newer ones, called `add-a-thing@3f2a9c1e`.
Run `trib land` again when the newer ones are ready, and they come next in line. If the
earlier ones are handed back, fix that on top and run `trib land`: what is on the branch now
is then tried by itself. Work is taken back if you change or remove its commits, delete the
branch, or run `trib drop`. If the branch has a pull request, newer commits need another
approval, so only what you hand over last can land.

You can stop waiting at any time. Running `trib land` again says how the work is doing.
With `--stack` or `-hotfix` it waits unless you add `-no-wait`, because there is more to do
once those have landed.

The remote must support atomic pushes, and the worker needs permission to delete
requests. Some hosted agent environments let a client push branches but no other
refs. There the request is a branch, `trib/requests/<target>/<branch>`, which the
worker removes in the same way. If neither location accepts the request, the
command reports an error and leaves your commits alone.

### Branches that landed

An hour after work landed, `trib watch -land` deletes its branch on the remote. **This is on
unless you turn it off**, also for work that landed before you updated to a version that does
this. Your main branch has all of the commits, so nothing is lost. Say in `trib.yaml` how
long branches should stay:

```yaml
cleanup: 7d # or 90m, 12h and so on, or never
```

A branch only goes if all of this is true:

- trib landed its work, by itself or with a branch on top of it. trib leaves branches alone
  that were merged in another way, and those that have no commits of their own yet.
- Main has all of it, and nobody has pushed to it since.
- No open pull request is from it or into it. trib only knows that with an
  [adapter for the forge](#asking-for-a-persons-approval), and deletes nothing while that
  can't answer.
- No branch that hasn't landed builds on it.
- Its work wasn't taken out of main again. Whoever mends that may need the branch.

It never deletes the main branch, hotfix branches, or another branch that trib lands work on.
If the remote protects a branch, that stays. If you land long-lived branches with
`trib land`, such as one for each release, protect them or use `cleanup: never`.

You can go on using a branch after it is gone: pushing to it or running `trib land` makes it
again. Your own clone keeps its copy. `trib events` says which branches were deleted, and
`trib events -json` has the commit that each was at, so this brings one back:

```
git push origin <commit>:refs/heads/<branch>
```

To see what would go before it does, run this. It deletes nothing, and also says which
branches stay although main has all of them, and why:

```
$ trib cleanup -dry-run
trib watch -land deletes a branch 1h after its work landed on main. This only shows which.

Due now (1)
  add-a-thing     3f2a9c1e

Due later (1)
  fix-the-thing   91c7d0b2  in 40m

Stay, though main has all of them (1)
  next-thing      5be01f7a  it may be new, without commits of its own yet
```

It works with any version that runs `trib watch`, so you can look before you update that.

trib looks every 5 minutes and deletes at most 50 at a time, so the first time can take a while.

### Keeping work from going around trib

It is easy to run `git push` on main out of habit, or `git commit` where `trib commit` would
have saved landing a run of the checks. Two of git's own hooks can catch that. They are off
until somebody turns them on in a clone:

```
$ trib guard on
on   pre-push     refuses a push to main, and says to use trib land
on   post-commit  says which checks a commit has no pass for, and stops nothing
trib guard off turns them off; git push --no-verify gets past the first one
```

That goes for all worktrees of the clone. `trib guard` alone says whether they are on. If work
lands on another branch, name it with `trib guard -ref trunk on`.

- The first hook only looks at pushes to that branch of `origin`. `git push --no-verify` gets past
  it. trib's own pushes do that too, so landing isn't affected.
- The second one names only the checks that see files which the commit changed. It stays quiet
  about commits of `trib commit` and in a rebase.
- Where trib isn't installed, the hooks do nothing. If a project comes with its own way to run
  trib, name that, as in `trib guard -run script/trib on`.
- With git 2.54 and newer, the hooks are in the clone's git configuration, and run beside those of
  Husky, Lefthook, pre-commit or your own. An older git has only one file for each hook. trib writes
  those if there are none. Otherwise it changes nothing, and prints the line to add to each.
  Only one command in a `pre-push` hook can read what is being pushed, so a hook that already
  reads it has to pass it on.

They prevent mistakes, and stop nobody who wants to get around them. For that, protect the
branch where the repository is hosted. These aren't the [hooks](#hooks) in `trib.yaml`, which run
your programs when something happens to work.

### Hearing of conflicts early

`trib commit` and `trib land` warn when your work conflicts with the main branch, with work
in line, or with a branch that someone else is working on:

```
warning: conflicts with fix/login, which is in line to land, in auth.go. If that lands first, merge origin/main after it has
```

`trib commit` looks while the checks begin, so that you can stop and merge before you have
waited for them. `trib land` looks before it hands the work over. Neither stops for a
conflict: what to do about it is up to you. A conflict that a whole stack has is one warning,
about the lowest branch that has it. Files that merge cleanly aren't mentioned.

They compare the 50 pieces of work that matter most, those in line first, and go on without
an answer after 10 seconds or if the remote can't be reached. `trib commit` compares with
`main` unless you give it `-ref`. It leaves out branches begun with `trib hotfix`, and
`trib land` doesn't warn about a hotfix or with `--stack`.

### Putting a change first

A change that keeps running into others, or that others wait for, can go before all of them:

```
$ trib prioritize -by "Ann" -why "a refactor keeps getting in its way" feat/batching
```

Without a branch it is about the current one, and hands that over if it wasn't yet. For any
other, the work has to be handed over already. This only changes the order: the change still
needs its checks and approvals.

- It is tried next, with what it builds on and without the rest. If several were put first, they
  go in the order in which that was asked.
- Work that conflicts with it is held until it has landed, and handed back then if it still
  conflicts. If such work is being checked at the time, trib stops that. Other work that is
  being checked goes on and can land before it.
- It stays first until it lands, also if it is handed back or changes. Conflicting work waits
  an hour at most for a change that can't be tried, such as one that needs a fix or an approval.
  What you add to the branch afterwards doesn't go first, unless it fixes what was handed back.
- `trib prioritize -undo feat/batching` gives it its old place back, and `trib drop` ends it too.

`trib status` says what was put first, by whom, and what made way for it. `trib events` has it
as well. Leave it to people to ask for this, since it costs everybody else.

### Pausing the queue

A person can stop landing for a while, such as during an incident or a migration, and trib
does nothing to `main` until somebody resumes it:

```
$ trib pause -by "Ann" -why "moving the database"
$ trib resume -by "Ann"
```

- Work can still be handed over, and stays in line. Whoever waits for it hears who paused
  landing, and why. Checks that run already finish, so what passes them lands right after
  `trib resume`. No others start for work in line.
- trib doesn't revert or quarantine anything on `main` either. It goes on checking what is there
  already, and promotions go on. People can still push to `main` themselves.
- Hotfixes still get to the environment that they are for. `main` gets them after the pause.
- `trib pause -new` does the opposite: `trib land` refuses new work, and what is in line lands.
  That empties the queue. Add `-landing` to pause both. `trib resume` ends both, or just one with
  `-landing` or `-new`.
- What is landing at that very second may still land.

`trib status` and `trib events` say who paused what. The dials don't count the time as waiting.
A pause also outlives a restart of `trib watch`, because it is a branch,
`trib/requests/@pause/main`. If trib can't read that, nothing lands. As with putting a change
first, leave it to people to ask for this.

### Previewing conflicts

To look at any other time, and at all other work, commit and run `trib conflicts`. It compares
the committed HEAD separately with the target (default `main`), queued work and
active or quiet branches from status. Use `-ref` for another target or `-local`
to skip fetching. Staged and unstaged changes stay out of the preview.

Git tries each merge without changing your checkout. The report separates
conflicts from files both sides changed cleanly since their common ancestor.
For other branches, it omits overlaps inherited from the target and conflicts
already present there on paths your branch left alone.
If the reported parent changed, restack with your stacking tool and check again.
A clean preview can change as branches move or multiple changes land together.

`trib conflicts -json` includes the head SHA, each compared tip in `against`,
and the parent in `restack` when needed. A comparison can list `conflicts` or
`shared` paths, or flag unrelated history with `unrelated`. Findings are advisory
and exit successfully. This command never submits work or changes the queue.

### From an agent

Any agent that can run shell commands can use trib, and `trib help` is all it needs to read.
To have it reach for trib by itself, add the skill, which says when to use which command. It
is an [Agent Skill](https://agentskills.io), a format that many agents read. `trib init` adds
it for you, or you can do it yourself:

```
mkdir -p .agents/skills/trib && trib skill > .agents/skills/trib/SKILL.md
```

Codex, Gemini CLI and GitHub Copilot look there. Claude Code looks in
`.claude/skills/trib` instead. Run it again after an update of trib. The skill adds nothing
that the commands don't do.

Most agents stop a command that runs for too long, often after a few minutes. So have
them run `trib land`, which returns once the work is handed over, or `trib land -wait 90s` to
get an answer too. The exit status says how it went:

| Status | Meaning | Next |
|---|---|---|
| 0 | it was handed over, or with `-wait`, it landed | go on with other work |
| 1 | it was handed back, or a check failed | fix what the output says, and run it again |
| 2 | trib couldn't get an answer | the output says why |
| 3 | it is still queued | run the same command again |

If the agent's sandbox stops the command anyway, nothing is lost: the work stays queued.
`trib commit -wait 90s` works the same way, with the same statuses: 3 means that the checks
are still running. If the sandbox also ends whatever the command started, checks that passed
still count, but one that takes longer than a command may run never passes. Have the agent
use `git commit` there, and `trib land` to get the answer.

Cloud machines often start from a shallow clone. trib needs the history to tell what has landed,
so its first command there fetches the rest.

An agent has to be able to write to `.git` and reach your git server. Some sandboxes allow
neither at first. Codex keeps `.git` read-only and the network off, for example. trib
doesn't need a home directory it can write to, though checks start from nothing without one.

### Who made each change

When a coding agent runs `trib commit`, `trib start` or `trib land`, trib notes which agent it
is and in which session, so that the work of many can be told apart even if they all commit
under one name:

```
Trib-Agent: codex session=0199a213-81c0-7800-8aa1-bbab2a035a53
```

trib knows Claude Code, Codex, Cursor, GitHub Copilot, Gemini CLI and others by the variables
they set, and any that sets `AI_AGENT`. Not all of them give their session. Without an agent,
nothing is added, and the work lands just the same. These variables say more, or correct it:

| Variable | Meaning |
|---|---|
| `TRIB_AGENT` | the name of the agent, or `none` to leave agents out |
| `TRIB_SESSION` | what tells it apart from others like it |
| `TRIB_PERSON` | whom it works for, if it commits under a name of its own |

In `trib status -json`, commits, branches and requests have them as `agents`, the latest
first, and `person`, which is the author unless `TRIB_PERSON` said otherwise. Commits made with
`git commit` don't name an agent, so work with only those gets the one that announced it or
handed it over. The merge that lands work repeats them. Like all of a commit, they are there
for anyone who can read the repository. Nothing checks that they are true.

On the dashboard, choose **By person**, **By session** or **By folder** above the river. The river
then has a lane for each of them with work on its way, down to what is queued, and the lists are
grouped the same way. trib checks and lands work of several together, so the lanes join there, and
the color of a dot says whose it is. The number above a lane is the one in the list. The lane with a
**+** has work that belongs to several. With more than five, four have a lane: those that you
opened, that failed or that have the most work. The others share one. What failed, hotfixes and
prioritized work keep their own colors. Beside work on its way, the list has what each person or
session landed. A session goes by the title of its latest work. Pick a lane or open a group to see
its work, and to make it stand out in the river. If a tool supplied no session ID, its work appears together under the tool’s name with
“session unknown”.

### In the queue

`trib status` and the page show what is in the queue. `trib times` shows how long
work waited to land, checks included, and how many landed together.

The landing worker reports its build commit, capabilities and active checks under
`refs/trib/workers/<branch>`. Check `trib status` or `trib status -json` (under
`queue.worker`) after a deployment. Compare the version with the intended release.
The worker reports once a minute even when idle. After three minutes without a
report, status shows `quiet`. A network outage can also interrupt reports.
During landing, `trib land` and `trib status` show elapsed check times and the median
of recent successful runs when at least three timings are available.

### Finding the cause of a failed batch

TRIB fills one batch in queue order and runs its checks concurrently. It skips
requests that conflict or need a missing parent. The risk hook can ask for a
request to be tested alone.

With `trib watch -land -split-concurrency 4`, TRIB can investigate a failure
with up to four runs at once, including any landing. The default is one.
This limit applies only while finding the cause of a failure. It does not
limit the number of checks that can run together in one batch.

TRIB narrows the search to changes that could have caused the failure and
tries the failed checks on smaller parts. Cleared work can land while the
search continues. Every landing still has to meet all the requirements on
the combined tree. Matching evidence counts as usual.

### Testing the next batch before its turn

`trib watch -land -workers ADDR -ahead` puts the next batch together while one is still
being checked, and tests it on top of that one, as if it had landed already. If it does
land, the next batch has a head start, or lands at once. If it doesn't, what was tried on
top of it is given up, and that work starts again.

In queue order, the next batch must have at least six compatible requests
(change this with `-ahead-min`) and at least the median size of the last 20
ordinary batches landed by this watcher, rounded up. The first batch never
waits for more work.

This only uses workers that landing leaves idle, and gives them back when something
urgent comes. While more than a quarter of the last eight batches failed, trib doesn't do
it. Nothing lands on a guess: the evidence only counts if main has exactly the files that
the batch was tested on. TRIB pauses speculation while investigating a failure.

Even without `-ahead`, work already covered by evidence can pass a running
batch if it leaves that batch's check inputs unchanged.

### Replacing a landing worker

`trib watch -land -drain 20s` gives the active landing up to 20 seconds to finish
on shutdown. The CLI defaults to immediate cancellation. The deployment script
uses 20 seconds. Allow additional time for the final queue report before
forcing the process to exit.

If checks are interrupted, the watcher records completed passes in the shared
queue report. A replacement can reuse them for 30 minutes when the request IDs,
merge tree and check inputs still match. It checks approvals again. Clean runs
and distrusted checks skip this recovery. Running checks restart. A hard kill
before publication can lose this progress.

During a landing, `trib status` shows queue position, time since submission and
time checking. The estimate uses the slowest remaining parallel check. It is
omitted while jobs are waiting, when history is insufficient or when a running
check is already past its median.

If the new watcher starts before the old one has ended, the newer one speaks for the queue
report and the others from then on. The old one can still land what it was checking, but
what it says about the queue, the stages and promotions is no longer written down, and it
doesn't quarantine or revert anything. If the newer one says nothing for three minutes, the
older one goes on. This goes by when each of them started, so their clocks have to agree.

### Landing a stack together

Open a pull request for each branch, each into the one below it, and run these commands from the
top branch. Leave the individual branches out of the TRIB queue.

```sh
trib land --stack --dry-run
trib land --stack
```

This runs the [adapter for stacks](ADAPTERS.md#landing-a-whole-stack) on your machine, so install
it there: `trib-stacks-stackit` for `stacks: stackit`, or `trib-stacks-github` for `forge: github`
without one for stacks.

**With GitHub alone**, for its own stacks and for pull requests chained by hand:

- Every pull request has to be approved first. `--dry-run` lists what is missing.
- trib then takes the stack apart on GitHub, points each pull request at main, and lands the top one,
  so GitHub shows all of them as merged. It uses your sign-in with `gh`.
- If the work is handed back, trib makes the stack again. `--abort` does the same before it lands.
- After `-wait` or `-no-wait`, run the same command again in the same clone to go on.

**With Stackit** 0.32 or later, submit the member PRs with it first. The rest of this section is
about that.

The preview lists the PRs without opening one. Before preparing anything, the
client needs a live worker running with `-land` and a forge adapter.
Stackit prepares a consolidation PR on the submitting machine. TRIB checks
and lands its pinned head as one request. Only TRIB pushes to main.

Approve **the consolidation PR or every member PR** at the exact commits
shown. A draft or request for changes on any of them blocks both paths.
TRIB checks the merge tree, member heads, bases and reviews again before
landing. A changed member requires a new preparation.

The page groups matching member branches under the queued consolidation.
Expand it for the individual links and approvals, or search for a member PR.
In `trib status -json`, the request's `stack.approval` is `pending`,
`consolidated` or `individual`. If the member tips or forge records no longer
match, the individual branches reappear.

After a timeout or `-no-wait`, run `trib land --stack --resume 27` from any
Stackit-enabled clone with the same GitHub origin, using your consolidation
PR number. The adapter reads back what is in that PR, and TRIB checks it, follows an existing
request, and finalizes after landing. It never resubmits withdrawn work.
Alternatively, run `trib land --stack` again on the same
branch in the same clone. It resumes the request or asks Stackit to finalize
the landed PR and clean up. Retry the same command if cleanup fails. To
withdraw before landing, use `trib land --stack --abort` from that branch.
Check `trib status` if a worker was already finishing the landing.

### Landing each branch separately

Submit each branch of a stack with `trib land`. When the queue can see
both requests, it tests them in the same run, so a stack that passes lands in one go, each
branch with a merge of its own and the parent first. If the checks fail, trib works its
way up from the bottom: a child never lands without its parent, and waits while that is
handed back or needs an approval. If a parent is handed back, fix it and resubmit it.

As with any work that lands together, only the end result is tested. So a parent that would
fail by itself can land if its child, in the same run, repairs it.

If you rewrite or remove a parent that the worker saw in a waiting child,
the child stays held while it includes the superseded commit. Restack the
child and submit its new tip. In `trib status -json`, `blockedBy` names the
parent and `restack: true` flags this case.

In `trib status` and the dashboard, expand or read the branch details to see
where a parent relationship came from and which commits recorded passing checks.
For held work, follow the suggested next step. It can point several levels down
a stack to the branch that needs submission, repair or approval.

In `trib status -json`, `onSource` identifies the source of `on` (Git ancestry
or the adapter name). For work with file changes, `evidence` maps first-stage
checks to commit IDs and `unproven` lists checks without matching evidence.
These describe the branch tip. The worker checks the actual merge separately
and can reuse evidence if the inputs still match. A request's `next` gives
recovery guidance when available.

A configured stacks adapter can identify an unsubmitted parent, even after a
rewrite. Submit that parent too. Without an adapter, Git ancestry only orders
requests the worker sees together. Submitting the top alone can still take
unsubmitted commits with it. Push and submit parents first. Use your stacking
tool to restack, then resubmit changed tips. See [ADAPTERS.md](ADAPTERS.md).

Anyone who can push a branch can land it. To have a person look at some of the work first,
see below.

### Asking for a person's approval

In this sample dashboard, two changes depend on pull request #32. The
index can land while the search box waits for approval.

[![TRIB shows the four search branches and the two changes waiting on review #32](doc/src/assets/demos/review.png)](doc/src/assets/demos/review.png)

trib can hold work until a person has approved its pull request. That takes an adapter for
your forge, and the first one is for GitHub:

```yaml
adapters:
  forge: github
approval: [deploy, "db/migrations"]   # optional
```

- **Opening a pull request asks for an approval.** The work still goes through the queue with
  `trib land`, like any other, but it is held until someone approves. Then it lands by itself.
  So open the pull request before you hand the work over.
- **Work without a pull request just lands**, unless it changes one of the files that
  `approval` lists. Those always take one, and so does `trib.yaml` itself. The patterns work
  like `files` above, so `["**"]` means everything. What counts is the list on main, not the
  one on the branch.

An approval is for one commit. If anything changes after that, the work needs another one.
Handing it over doesn't count as a change. If someone asks for changes, the work is
handed back until they approve or withdraw that, and a draft waits until it is ready.

**Closing a pull request without merging it stops the work**, even while its checks run. It is
handed back, and so is other work that includes its commits, until you reopen it or somebody
opens another one. Only a branch that was rewritten without those commits counts as new work.

Work that includes the branch of another pull request waits for that approval too. A
stacked pull request has to go into main by the time it lands. trib says so when that is
all that is missing: a forge can't show it as merged otherwise.

If trib can't reach the forge, work it already knew about carries on as before. Newer work
waits, because someone may want to look at it. That includes a token that expired. If it can't
be replaced soon, take `forge` out of `trib.yaml` with a push to main or your forge's merge
button, since that change would wait in the queue as well. See [ADAPTERS.md](ADAPTERS.md#forge) for what
GitHub needs, and for how to approve a pull request that your agent opened as you.

## Stages and environments

Stages run in order. The first one checks the newest commit on the branch, and is
what work has to pass to land. Each later stage only takes commits that passed the
one before it, so it can be slower. `trib watch` follows them all, and the later
ones never hold up landing: checks on this machine run one at a time, and give way to work
that wants to land. After giving way for 10 minutes, a check runs next to it.
[Workers](#running-checks-on-other-machines) don't share a machine between the two either.

A stage can check a commit where it runs, instead of its files. Give it an
`environment`: a URL that answers with the full hash of the commit running there, or
[a step](https://jonnii.github.io/trib/release-script/#say-what-runs-there) that finds out.

```yaml
stages:
  - name: fast
    checks: [vet, test]
  - name: staging
    environment: https://staging.example.com/version
    checks: [staging-up]
  - name: production
    environment: https://www.example.com/version
    checks: [production-up]
```

trib asks each environment what it runs and moves two tags:

- `env/staging` is the commit staging runs, whether or not it works.
- `confidence/staging` is the newest commit that passed its checks there.

A confidence tag tells you about one commit. Suppose staging passed A, skipped
B and then passed C. You can promote C or go back to A if trib recorded its
pass. B stays ineligible even though C contains it. A fix in C might be what
made the checks pass.

If staging deploys whatever lands on main, promoting a commit goes like this:

```
$ trib status
staging: running 5db743e8, which passed

production: running d5f8ce69, which passed
  5db743e8 passed staging and is 2 commits newer
```

Then deploy 5db743e8 to production in your usual way, or have trib do it (see below), and
trib checks it there too.

An environment can run a commit that hasn't passed the stage before yet, such as when
staging deploys main right away and a slower stage comes before it. trib checks it there at
once, and remembers a pass. `confidence/staging` only moves to that commit once it has passed
the stage before too, even if staging runs something newer by then. A commit that the stage
before skipped can't pass, and isn't checked.

If an environment runs the trib that lands your work, its page can answer while nothing
lands. Add `lands: true` to its stage, and a commit only passes there once that version of trib
has also landed work:

```yaml
  - name: production
    environment: https://trib.example.com/version
    checks: [trib-up]
    lands: true
```

Its checks run at once. Until it has landed work that it had to check, `trib status` says that
the stage waits for that. The stage fails if work is in line there and nothing lands or is handed
back for 15 minutes, or three times what the checks usually take if that is longer. It doesn't
while the [line is stopped](#when-the-environment-breaks) or the branch itself is broken. Work that came with all of its evidence doesn't count, and neither do
checks that the version before it finished. Each merge says which version made it and how many
checks that ran, as `trib=` and `checked=` in its `Trib-Landed` trailer. For that, trib has to
know its own commit: set `TRIB_VERSION`, or build it from a clone.

Checks run on the machine that runs `trib watch`, so they have to be able to reach
the environment. A check that fails is tried again every 5 minutes, since an
environment can recover without a new commit.

### Release candidates by environment

A commit is a release candidate for an environment when it meets that environment's
requirements. The same commit can be ready for UAT while production still needs a
comparison run and a person's approval. List environments in order, for example
dev, QA, UAT, production. A stage like fast or soak with no `environment` moves
a confidence tag and adds a requirement along the way.

Give a destination its own [promotion hooks](ADAPTERS.md#promotion-hooks) to ask
your team's tools about a commit before deploying it. Each required hook must pass.
Advisory answers appear in the preview and leave the decision to whoever promotes.

```yaml
  - name: production
    environment: https://www.example.com/version
    checks: [production-up]
    deploy: railway
    promotion:
      required: [backtest, compare-uat, sign-off]
      advisory: [risk]
```

Here the watcher asks `trib-hook-sign-off` for a decision once the commit has passed
the preceding stage. The hook can return pending until someone approves or declines
in your team's review tool. An expensive check can start then, or its hook can look
up a result your CI prepared earlier. `production-up` runs after deployment.

Deploy a watcher that understands `promotion` before adding the setting. Install
the programs on its PATH. The watcher enforces the requirements for deployments
through trib, including rollbacks and hotfixes. An environment deployed outside
trib needs its own enforcement.

### Promoting

`trib promote production` shows what production would get if it ran the newest commit that
passed the stage before: each piece of work, who made it, and which checks passed where. It
starts with what is worth a look, such as work that was reverted on the way or has no
evidence. It changes nothing. Name a commit to see that one instead, and add `-json` for a
tool.

In this sample preview, the candidate passed staging. **Worth a look** flags a
Dockerfile change and a change with missing evidence. Select **View diff** to
inspect the files before deciding whether to promote.

[![Production preview with the current and proposed commits, check results and changes](doc/src/assets/demos/promotion.png)](doc/src/assets/demos/promotion.png)

The preview and the page show what the previous stage knows about each
commit. In JSON, `verification` and `choices[].verification` describe that stage.
For the selected commit, `candidate` says whether it qualifies for this destination.
See `hooks` for individual answers and `refused` for what blocks promotion.

| Status | What the previous stage recorded | Can it be promoted? |
|---|---|---|
| `verified` | A pass for this commit | Yes, if the other requirements hold |
| `superseded` | A pass for a newer commit and none for this one | No |
| `unverified` | No pass for this commit or a newer one on the branch | No |

A missing record can mean that the stage skipped this commit, failed on it,
or ran before trib kept history. A stage can still reuse check evidence and
carry a pass over changes to ignored files. The stage must record the resulting
commit as verified. Both the client and the watcher check eligibility.

With an adapter for where you deploy, or [a script of your own](doc/src/release-script.md), trib
also does it:

```yaml
  - name: production
    environment: https://www.example.com/version
    checks: [production-up]
    deploy: railway
    notice: [deploy, "db/migrations"]   # optional: mention changes to these
```

```
$ trib promote -from d5f8ce69 production 5db743e8
asked for 5db743e8 on production
deploying 5db743e8, asked by Ann: page is building
production runs 5db743e8, and it passed there
```

- `-from` is the commit that you saw running there. If something else runs there by the time
  trib gets to it, trib refuses, because that isn't what you looked at.
- Only a commit that main has been at, and that has passed the stage before, can go there, or
  a [hotfix](#hotfixes).
  What becomes ready while you look isn't included.
- To go back, use the same command with an older verified commit. The preview
  shows what it would take away. If production never verified that commit,
  trib checks it when it runs there and keeps the newer confidence tag in place.
- The machine that runs `trib watch` does the work, and the request reaches it through the
  repository. So you need no access to where things run, but you do need to be able to push refs
  other than branches. `trib status` says how it goes, and [`trib releases`](#what-went-out) what went
  out before.
- Anyone who can push that can promote, agents too, and the name is the one in their git
  settings.

The links at the top of the page open a section beside the river, or over it on a phone:
**History** is what landed, **Environments** what runs where, **Speed** how long work takes and
**Workers** what checks run on. **River** closes them.

Choose **Environments** to see where each version runs, with the
last destination at the top. This includes environments deployed outside trib. Open **Checks**
to see what trib checked there and what has to pass before a commit can go there. For example,
a soak test between staging and production appears under production’s requirements. A stage
may already be checking something newer. Choose **Review candidate** to see the evidence for
the particular commit you would deploy.

The page has this at the top, under "Promote to production": what is ready from main and what is
ready as a hotfix, each with its own button, and what newer commits still wait for. A button shows
the same as above first, with every changed line. **Other versions** is for going back, and
**Releases** has what [went out](#what-went-out) before. To let people promote from it too, give
`trib watch` its address with `-page https://…` and its password in `TRIB_PASSWORD`. Then
everybody with that password can promote, and trib notes the user name they gave. If people
[sign in with GitHub](#signing-in-with-github), only those who can push can promote, and trib notes
their account. The page
still can't write to the repository: `trib watch` asks it what people decided.

What was promoted before trib could do this can't promote anything itself. So don't put trib
back to such a version with trib.

### What went out

`trib releases production` lists what trib put there, newest first: when, who promoted it, and
each change that came with it.

```
$ trib releases production
2026-12-25 18:01  c397ca39 Fail the production check when nothing can land
  runs now, by Ann
  brought 2 changes:
    c397ca39 Fail the production check when nothing can land (Ann)
    bf7ed612 Switch on the production check that waits for a landing (Ann)
```

- A release is compared with what ran before it. So a rollback has what it took away, and work
  that got there first as a hotfix says so when it comes again with the branch.
- Deployments that failed are listed. Promotions that trib refused aren't, since they never
  got that far.
- It shows the last 10, or as many as you say with `-n`. `-json` also has the files.
- trib keeps up to 1,000 promotions of each stage, in `refs/trib/promote/done/`. It only knows of
  those that it carried out itself.

The page has the same under **Releases**, next to what can be promoted, and shows the diff of each.
Its address stays about that list, so you can send it to somebody.

[![Releases to production by day, with a failed one, a hotfix and one that went back](doc/src/assets/demos/releases.png)](doc/src/assets/demos/releases.png)

### Hotfixes

When production needs a fix now, main may have a lot more that isn't ready. A hotfix goes on
top of what production runs, and brings nothing else:

```
$ trib hotfix production fix/login
made fix/login off d5f8ce69, which is what production runs
$ trib commit -m "Let people log in again"
$ trib land -hotfix production
landed on trib/hotfix/production as 7c21b0aa, 1m12s after it was handed over
$ trib promote production
```

`trib watch -land` lands it on `trib/hotfix/production`, a branch that it makes when the first
hotfix comes. More hotfixes go on top of each other there. They need the checks of all
stages before production, except for those of stages with an environment, such as staging,
which never run a hotfix. You can [ask for less, or for more](#what-a-hotfix-needs). An open pull request holds a hotfix like any other work.
`trib promote production` then proposes the newest hotfix, and a person still decides. The page
lists it beside what is ready from main.

To show a hotfix on the page before there is anything to push, run `trib start` on its branch.
That and `trib commit` put a `Trib-Hotfix-For: production` trailer in the commits of a branch that
`trib hotfix` made. It only says what the work is, and changes nothing about how it lands.

If there is no time for a check, a hotfix can skip it, with the reason:

```
trib commit -skip test,soak -why "nobody can log in" -m "Let people log in again"
```

That puts `Trib-Skip` and `Trib-Skip-Reason` trailers in the commit, which you can also write
by hand. They only count on the hotfix branch. trib runs the skipped checks once the hotfix has
landed there, without holding it up, and `trib status` and `trib promote` say how they did.

With workers, the checks of a hotfix get the next one that has room, before any other work.

Main needs every hotfix too, or the next promotion would undo it:

- trib merges each one into main as soon as it lands, first in the queue and with all of main's
  checks.
- If it conflicts or fails there, `trib status` says so. Merge it into a branch off main by
  hand, or write a better fix there, with the trailer `Trib-Hotfix: 7c21b0aa` in its commit
  message. Land that as usual.
- Until main has a hotfix in one of these ways, and that wasn't reverted or quarantined since,
  trib refuses to promote a commit from main that lacks it. It takes your word that a commit
  with the trailer does the same. A test that comes with the hotfix, and goes to main as
  well, is better proof.

A hotfix is checked on top of what production runs, so promoting something else in the meantime
makes it start over. The page and `trib promote` say so while one is being checked.

Once production runs a commit from main again, the hotfix branch is gone. Going back to what
production ran before takes a hotfix away, and `trib promote` warns about that. `trib hotfix
production` shows the hotfixes there are and whether main has them.

#### What a hotfix needs

A stage with an environment can have rules for its hotfixes:

```yaml
stages:
  - name: production
    environment: https://www.example.com/version
    checks: [production-up]
    hotfix:
      checks: [fast, { soak: { budget: 1m } }]
      attest:
        - What is broken in production?
        - How did you check that this fixes it?
        - What could it break, and how would we undo it?
```

- `checks` names stages, single checks, or checks with other
  [parameters](#checks-with-parameters). A hotfix waits only for those, and can't skip them.
  The rest runs once it has landed, and gives way to other work. `trib promote` says how that
  went. Without `checks`, a hotfix needs all of them, and can skip some as above.
- `attest` has questions for whoever makes the hotfix, often an agent. `trib land -hotfix
  production` lists them and doesn't go on without an answer to each:

  ```
  trib land -hotfix production -answer "Nobody can log in" -answer "Logged in with it" \
    -answer "Only the login page. Go back to d5f8ce69"
  ```

  The answers are in the commit on the hotfix branch, with who gave them, and `trib promote`
  shows them to whoever decides. They are somebody's word and no proof, so ask for checks as
  well. New commits need new answers, and handing over the same ones again doesn't.

The rules are those of the commit from main that production runs or that its hotfixes are on
top of. So a hotfix can't change them for itself, and new rules count once a commit that has
them is promoted.

Hotfixes go through `trib watch`, so they need it to work. If that is what broke, deploy in your
usual way.

## Sharing tags

If the repository has a remote named `origin`, `trib run` and `trib status` work
on origin's branch and use origin's tags, so every machine sees the same state.
`trib run` pushes the tag it moves. When two machines race, the newer verified
commit wins. Pass `-local` to use only your own branch and tags. The next run
without `-local` replaces them with origin's.

When a confidence tag moves, trib saves its previous target in
`refs/trib/passes/<stage>` in the same atomic push. A rollback that passes
for the first time adds a record there too. Give the watcher permission to
write those refs and use a remote that supports atomic pushes. Trust anyone
who can write the history as you would someone who can move the tags.

Upgrade the watcher first. Existing confidence tags count immediately.
Earlier passes that left no record cannot be reconstructed from commit
order or timings. Check your intended rollback target with
`trib promote production <commit>` before deploying. If its pass is missing,
choose a recorded release or submit a revert through the usual checks.

git by itself won't update a tag it already has. To make a plain `git fetch`
follow them too, run this once in your clone:

```
git config --add remote.origin.fetch '+refs/tags/confidence/*:refs/tags/confidence/*'
git config --add remote.origin.fetch '+refs/tags/env/*:refs/tags/env/*'
```

## Watching

Leave `trib watch` running on any machine that can push to origin. It looks for
new commits every 10 seconds, or as often as `-every` says. If several arrive
at once, it checks only the newest. It checks a failing commit once and then
waits for a newer one, so use `trib run` to try the same commit again. If the
network or a push fails, it keeps retrying without repeating checks that passed.

## Seeing what's happening

`trib serve` shows a branch on a page at http://127.0.0.1:7337. `trib status` prints how
far each stage has got, what is being checked now, and what broke, and `trib status
-json` has all that the page shows, for programs and agents.

Every part of the page is at http://127.0.0.1:7337/components/ too, drawn with made-up data, for
people who change how it looks.

The top of the page says how the branch is, with a dial for each thing that shows whether work
goes through as it should. The thick part of a dial is its normal range. If all are in it, there is
nothing to look at. One that isn't is orange, or red if it is by far, and the top says why and what to
do, if trib knows. The top itself is only red if something is broken, so that work can't go on until
somebody does something. A phone has short names for the dials:

- **Since queue moved:** nothing landed or was handed back for this long while work is in line.
  Normal is up to 15 minutes, or three times what the checks usually take if that is longer.
- **Time to land:** the median of the last hour, or of the work still in line if that waits longer.
  Normal is up to three times what the checks usually take: the run that is under way, the work's
  own, and one to spare.
- **Check duration:** the longest check of a run that landed, as the median of the last hour. Normal is
  up to one and a half times the usual, and at least a minute more than that.
  Behind it are the times of every check, those before landing and those after. The dial only goes by
  the ones before.
- **Runs that landed:** of the last 10 runs in the last hour. Normal is 7 or more.
- **Newest version:** how long work has landed since a commit last passed all that comes before the
  last environment. Normal is up to 30 minutes.

What the checks usually take is the time of the slowest one that work needs to land, by the landings
of the last seven days. trib needs three hours with landings to know it. Work that is held for an
approval or for other work doesn't count, and nothing is off just because nobody hands over work.
`trib status -json` has them as `dials`, and `trib status` starts with `STUCK` if nothing lands or no
new version gets ready for that long.

If `trib watch` hasn't been heard for three minutes, the page and `trib status` say that before
anything else.

You can say yourself how long landing should take at most:

```yaml
dials:
  time-to-land: 10m
```

Point at a dial, or go to it with the keyboard, and it says what it measures, what is normal, and if
it is off or near its limit, the likely cause and what to do. Pick it to see all likely causes, such
as checks that wait for a worker, runs that fail, or work that passed and waits for its turn. Each
has the next step, or says that there is none. `trib status -json` has these as the `causes` of a dial.

Below that is what is behind the dial: every landing of the last three days and what its time went on,
every run of each check and what evidence saved, which runs landed nothing, and when a stage was
broken.

Behind the check duration, each check says whether it got slower or faster. That compares its last ten
runs in landing with up to 40 before them. As times go up and down anyway, it only counts if the usual
time changed by a fifth or more and the new runs are clearly on that side. If most other checks
changed the same way at the same time, it says that the cause is probably the workers.

It also counts the work of each day that came without evidence, and lists the latest. That is work
whose last commit has no evidence, so nobody used `trib commit` for it and the checks it needed ran while
landing. Work that changes only what `ignore` lists doesn't count, and neither does a last commit that
does only that. It doesn't ask whether the evidence was still good when the work landed.

If you didn't look at the page for half an hour, it says below the dials what happened while you were
away: how much landed and from how many agents, and what went wrong and was fixed.
"See all" lists it, by agent session. It goes once you have closed that list or hidden it, or after ten
minutes. The browser remembers when you last looked, so a phone and a laptop each have their own
absence. It goes back three days at most, or 600 landings.

Below that, the page lists what needs a person: pull requests to approve, commits left in
quarantine, and work that was handed back and that nobody touched for three hours. What holds
up the most other work comes first.

The river shows all work, with a dot for each piece, so that it still fits on a phone with
hundreds of them. The river is as wide as the work in it: first what nobody has handed over
yet, then what is queued, in groups that land on the
same run of the checks, and then what is being checked. Work that was handed back or that
waits for an approval sits at the side. So does work whose checks failed while trib makes sure that
nothing else is to blame, as "Set aside".

What people put first is purple, at the left end of the queue, and work that made way for it says so.
A branch whose pull request was closed isn't in the river any more, even if nobody deleted it.
It is listed under "Closed pull requests" until a new commit or reopening it brings it back.

A dot is hollow until its work is handed over, and comes in three sizes: up to 50 changed
lines, up to 400, and more. The ring around it shows how many of the checks that it needs to
land have passed: on its branch at first, and for real once it is being checked. There is no
ring if trib knows of none. Red with a cross means that a check failed or that it conflicts
with what has landed. A dashed one had nothing new for a day.

Joined dots are a stack: each builds on the next, also where they are in different stretches.
With more than a few of those, point at a dot or pick it to see the rest of its stack. The
lists show a stack as one, from its base up, and say what holds it up. Each stretch lists
only the work that it counts, and says where the rest of the stack is; pick that to see it.

Point at a dot to see its title, author and age. Its row lights up in the work list.
Point at a row or focus it with the keyboard to find its dot in the river. Pick a
stretch to list what is in it, or search for a title, an author or a folder to see where it
is. The time until work lands is an estimate from recent runs, and assumes that nothing
fails.

Press `/` to search and `Esc` to dismiss a selection. With the river in focus, use up and
down to move between stretches, then left and right to pick a dot and Enter to open it.
Opening a branch highlights its dependencies and the work that builds on it. Pick
**Follow branch** to keep its position above the river while you look at other work.
The link remembers the branch and shows where it landed while it is in the recent history.

If [workers](#running-checks-on-other-machines) run the checks, **Checking** has a
place for each check that they can run at once, hatched where one runs. Pick it to see what
each worker runs, for how long, and what waits for one.

Pick the name of a check that runs to see what it prints, as it prints it. That shows where a
check hangs. The names are links in the list of workers, in work that is being checked and under
a stage. This needs `trib watch -page`. The output goes from `trib watch` to the page only while
somebody looks, and never to the repository. `trib watch` keeps the last 64 KB of each of the last
40 checks until it stops. Some tools print nothing until they are done, such as `go test` for a
package without `-v`.

A [hotfix](#hotfixes) is orange, on a line of its own beside the branch that starts at the
commit that the environment had. The line joins the branch at the commit that brought the
hotfix there, and is dotted while that is on its way. It is red if a person has to help. Work
begun with `trib hotfix` is orange from the start, and so is its way through the queue to the branch.

On wide screens the work is listed beside the river until you select something. With room for a
third column, from about 1340 pixels, the events are in that.
On a phone, search and its results sit above the river. When the queue is idle, the empty
stretches share a row. Details open full screen with matching events below them.

The river ends in the branch, drawn like `git log` with its tags: each stage is a label on
the commit it is at, so stages at the same commit share a line, and the commits between them
are what the later stage doesn't have yet. Beside the label is how far that is ahead of the next
environment. More than four commits between stages fold up. Pick a label to see how the branch
got there, newest at the top. **How to read this** below the river explains it in short.

Choose a name at the top, and the work of that person stands out in the river and in the lists.
The browser remembers it, and it is in the address, so a link can show it too.

While a stage is on its way to a newer commit, a line of its own runs left of the branch,
from the commit it has passed to the one it will be at if all goes well, where its label
waits as an outline. The line is hatched while the checks run or trib deploys, with how long
that has taken and usually takes. It is dotted while something else goes first, and red with
a cross where a check failed.

The line of the branch gets darker at each stage's tag, and turns red where a check fails.
Commits that were quarantined leave it for a line beside it, and those that were put back
join it again. An hour after main was mended, that folds into one row, as do long stretches
in which nothing broke.

What happened is beside the river, newest first, and grows as it happens. On a phone it stays at
the bottom of the screen. Pick a stage, a commit or a piece of work, or search, and only the
events about that are left. Pick an event, and the river shows where the work or commit is
now. Pick something again to let go of it. The steps of a landing, of a stage that
checks a commit and of a promotion are one entry, which says how that stands and which checks
failed on the way. Open it to see each step.

The address says what you are looking at, such as `/landing`, `/stages/soak`, `/commits/74d9a485df14`
or `/promote/production/74d9a485df14`. The search, how work is grouped and what you opened follow
in the query, as in `/queued?work=feat/x`. So a link shows somebody else the same, and the back
button and a reload keep your place. A link to an open piece of work finds it after it has moved
on to another stretch, until it lands.

With an [adapter for your forge](#asking-for-a-persons-approval), each branch also shows its
pull request. Work that was neither pushed nor announced with `trib start` isn't there, and
branches nobody touched for two weeks are left out, unless their pull request is open and not
a draft.

While `trib run` or `trib watch` works, it publishes its progress to origin under
`refs/trib/live/`, one small commit that is replaced each time. So you can follow
a watcher from any clone, without access to the machine it runs on. A plain
`git fetch` ignores these refs.

`trib events` shows what happened, one line for each thing: work that was started, pushed,
handed over, held, handed back or landed, checks and searches that started and ended, tags
that moved, promotions, and times when the line was stopped. `-follow` keeps going, and
`-json` prints one object per line for programs, which have to put up with kinds that they
don't know. `trib run` and `trib watch` write these down under `refs/trib/events/`, in order,
and keep at least the last 5,000. A watcher that starts again finds out what others did in
the meantime, but not what happened to checks while it wasn't there. The page shows the same
beside the river.

One go at landing some work is a run: the work goes on top of the branch, is checked once,
and then it lands or it doesn't. Every event of a run has its id in `run`, and `base` has the
commit it started on. If a run fails with several pieces of work, the ones it is split into
name it in `from`. A run that lands nothing ends with `run-ended`, whose `state` says why.
The merges that a run lands have its id in their `Trib-Landed` trailer. The page shows a run
as one event, which opens to its work, its checks and what became of them.

The events are where trib's state comes from. Each one also has what it changed about the
queue, a stage or its promotions, so all of them together say how things are now. What is
under `refs/trib/live/` and `refs/trib/queue/` is the sum of that, kept up to date in the same
push so that nobody has to add it up. A landing is one push too: the branch, the event and
the queue change together, or not at all.

`trib times` lists how long recent checks took, and the page shows that behind its dials. Use it
to see whether a change made your checks faster:

```
fast
  commit    finished          by      format  vet    test
  0254a07d  2026-12-23 02:12  commit  10ms    186ms  8.56s
```

`commit` and `land` rows come from the evidence in commit messages, and `run` rows from
whatever last ran `trib run` or `trib watch`, which keeps the last 20. They are
often different machines, so compare rows of the same kind. `clean` rows are the hourly
checks from nothing, on the same machine as the `run` rows.

Below that are the checks that failed and then passed on the same files, out of the last 50
times that happened. Leaving out environments, that means a check that isn't reliable, or one that
needed something a machine didn't have at first.

### Finding what to speed up

`trib times` has single runs. `trib bottlenecks` says where to spend your time if landing takes
too long. This is from trib's own branch, with some lines left out:

```
$ trib bottlenecks
main, 100 landing runs from 2026-12-25 01:30 to 2026-12-25 22:00; -n looks at more

110 changes took 6m27s to land on average, usually 5m9s, and one in ten over 11m25s
  its own checks                   3m21s  52%
  in line behind other work        2m23s  37%
  runs with it that were given up  29s    8%
  runs with it that failed         14s    4%

60 runs passed their checks in 3m55s on average, of which the longest check took 2m35s

what would make those runs shorter, each by itself, and by how much at least
  checks as fast as in the clean run, which has them one at a time         1m33s  40%
  never waiting for a worker that has to start or is busy with other work  43s    18%
  one more check at the same time, on another machine                      16s    7%
  test-3 in half the time                                                  11s    5%
  lint in half the time                                                    4.9s   2%
```

- It plays each of these runs again from when its checks began and ended, in the same order and
  places. So a check that takes long but holds nothing up is far down in that list.
- The other checks take as long as they did. If the checks share a machine, they get faster too
  when one of them needs less of it, so expect a bit more than it says.
- When the first line is the one with the clean run, the machines are the limit. Then what counts
  is all that the checks do together, and not only the longest one.
- Halving one of several checks that are about as long gains little. Ask about all of them:
  `trib bottlenecks -if 'test*=50%'`, or `-if lint=10s`, which can be repeated.
- A second table has what each check costs in all, also after landing, how often it failed or was
  reused, how long it takes before a commit and in the clean run, and whether that changed lately.

The batch summary counts every change landed in these runs, including one
handed over before the window. The breakdown of waiting time needs the full
history of a change, so it can cover fewer changes. Worker seconds count
completed checks in the selected runs, including failures. A cancelled
check with no recorded duration contributes nothing.

A prediction counts as used if its base came true and its answer passed,
failed or led to a split. The overlap is an upper bound on verification
time saved. It ends when the prediction becomes the primary batch or the
last check finishes, whichever comes first. Only runs whose speculative
state survives in queue history can be counted.

It only looks at the last 100 landing runs, or as many as `-n` says, so it stays quick on a
busy branch. The events go back for some thousands of steps, which on a very busy branch can be
less than that. The first line says which time it is about. After a change to the
checks, `-since 2h` leaves out what ran before. `-json` has the same for tools.

The page changes by itself when there is something new, usually within a second or two of
trib saying so. For that, `trib watch` needs to know the page (`-page`, as for
[promoting](https://jonnii.github.io/trib/stages/#promoting)): it then tells the page whenever it did something. Otherwise, or if
that doesn't get through, the page looks every few seconds while someone has it open.

While `trib watch` listens to it, the page keeps up even if nobody looks, so it opens without
waiting for the remote. If it last looked less than a minute ago, it shows that first, and what is new
right after. Browsers keep the page's scripts and styles until a new version is out.

A tab that was open when `trib serve` was replaced says so if the new version has another page,
and offers to reload. It never reloads by itself. A reload keeps what you were looking at.

The page never writes to the repository and only accepts connections from the machine it runs on. To
let others in, set `TRIB_PASSWORD` to at least 20 random characters and pass an
address such as `-addr 0.0.0.0:7337`. The browser asks for the password, and any
user name works. Put HTTPS in front of it, or the password travels in the clear.

Two addresses answer without the password, so that a stage can check the page itself:
`/version` gives the commit it was built from, and `/health` says whether it can read
the repository. If it was built without git's information, put the commit in
`TRIB_VERSION`.

### Signing in with GitHub

With one password for everybody, nobody can be shut out alone, and a promotion only has the name
that somebody typed. `trib serve -people github` lets people sign in with their GitHub account
instead:

| Access to the repository on GitHub | On the page |
|---|---|
| write, maintain or admin | see everything, and promote |
| read, if the repository is private | see everything |
| read, if it is public, since everybody has that | nothing |

A promotion then has the name of the account. trib asks GitHub what somebody can do every 5
minutes, and right before they promote something. Signing in lasts 12 hours. While GitHub can't be
asked, whoever is signed in can go on looking for an hour.

`TRIB_PASSWORD` is still needed, because `trib watch` uses it. It is also the way in while GitHub
is down, and a promotion made that way says so. To sign everybody out, change it.

It takes a GitHub App of your own, which may only read what the repository is called and who has
access to it:

1. Open this address with that of your page in place of `trib.example.com`, both times, and create
   the app: `https://github.com/settings/apps/new?name=trib-sign-in&url=https://trib.example.com&callback_urls[]=https://trib.example.com/signed-in&public=true&webhook_active=false&metadata=read`.
   Names of apps are unique on GitHub, so you may need another one. The app has to be public,
   because GitHub only lets the owner sign in to a person's private app. That lets nobody into your
   page. If only members of an organization need to sign in, it can be a private app of that
   organization. An app for several pages has a callback URL for each.
2. Generate a client secret and a private key on the app's page, and install the app on the
   repository.
3. Give `trib serve` the client ID, the client secret and the whole private key, as
   `TRIB_ADAPTER_GITHUB_SIGN_IN_ID`, `TRIB_ADAPTER_GITHUB_SIGN_IN_SECRET` and
   `TRIB_ADAPTER_GITHUB_SIGN_IN_KEY`. In the image, also set `TRIB_PEOPLE` to `github`, which
   adds `-people github`. Otherwise `trib-people-github` has to be on the `PATH`.

For a repository that isn't on github.com, [name your GitHub](#github-enterprise) too. Signing in
doesn't work yet for the pages of `trib host`. For another tool, [write an adapter](ADAPTERS.md#people).

### GitHub Enterprise

trib also works with GitHub Enterprise Server and with GitHub Enterprise Cloud on ghe.com. It has
been tested with made-up answers, and not with a real one yet.

- **Pull requests and stacks** need no setting. The adapters go by the address of the repository's
  remote. If that has another name for the server, set `GH_REPO` to `HOST/OWNER/REPO`. The token has
  to be from your GitHub.
- **Signing in, and connecting an account to `trib host`,** need `TRIB_ADAPTER_GITHUB_HOST` with only
  the host, such as `github.example.com` or `octocorp.ghe.com`. An account that is connected already
  stays where it is. In the addresses for creating an app, put your host in place of `github.com`.
- **The image** only knows the SSH key of github.com's server. For a clone over SSH from another one, set
  `TRIB_KNOWN_HOSTS` to its line for `known_hosts`, which your administrator can give you. If
  its certificate is from an authority of your own, build an image from this one that trusts it.

An internal repository counts as private, so everyone who can read it can look at the page. trib has
to reach your GitHub over https at the usual port. If your GitHub can't reach trib, it finds out what
is new by asking.

### Listening instead of asking

`trib land -wait` and `trib events -follow` ask the remote every 3 seconds whether there is
something new. With many agents that adds up. Give them the page's address, and they ask only
when the page says that something happened, or every 30 seconds in case they missed it:

```sh
export TRIB_PAGE=https://trib.example.org
export TRIB_NEWS_TOKEN=...   # the same as on the page
```

`trib land -wait` only hears about its own branch. Set `TRIB_NEWS_TOKEN` to a separate random
secret of at least 20 characters where `trib serve` runs too. It opens only `/changes.jsonl`,
which says that something happened and not what, so agents don't need the page's password, with
which they could promote. What happened still comes from the repository. If the page can't be
reached or refuses, the commands go on asking the remote as before. A page of `trib host` has no
such token, and the queue of a hotfix isn't on the page, so for those they ask the remote too.

### Scraping metrics

`GET /metrics` on `trib serve` returns Prometheus text format 0.0.4. Try
`curl -fsS http://127.0.0.1:7337/metrics` on a local page. The page's access
rules apply, including HTTP Basic authentication when you set `TRIB_PASSWORD`.
For a standalone password-protected page, set `TRIB_METRICS_TOKEN` to a
separate random secret of at least 20 characters. This lets a scraper read only
`GET /metrics`. Put the same token in the scraper's credentials file. Use HTTPS
when scraping across a network.

```yaml
scrape_configs:
  - job_name: trib
    scheme: https
    scrape_interval: 30s
    authorization:
      type: Bearer
      credentials_file: /etc/prometheus/trib.token
    static_configs:
      - targets: [trib.example.org]
        labels:
          project: example
          branch: main
```

Scrape one instance per project and branch to avoid double counting. The server
labels series by stage, check and state. A failed snapshot or history read
returns HTTP 503, so monitor `up{job="trib"}` for failed scrapes.

`trib_time_to_land_seconds` measures handover through landing, including holds
and checks. A consolidated stack handed over once counts once. Each timed
request in a batch counts separately. The first scrape rebuilds the histogram
from `Trib-Landed` trailers in available first-parent history. Later scrapes
add new landings. Rewriting or truncating history can reset the totals. Rates
measure changes since scraping began, so historical totals don't backfill a chart.

Estimate p90 over the last day with PromQL. Use 0.50 for the median or 0.99 for p99.
Check the sample count alongside the estimate, especially on quiet branches.

```promql
histogram_quantile(0.90, rate(trib_time_to_land_seconds_bucket[1d]))
increase(trib_time_to_land_seconds_count[1d])
```

New watchers also record `trib_landing_phase_seconds`. Each timed request
contributes one observation per phase, including zeroes. Older landings with
only a total stay out of all four phase histograms.

| Phase | What the watcher measures |
| --- | --- |
| `approval` | Observed holds at the approval gate, including drafts, forge delays and stack validation |
| `queue` | Remaining time before the successful attempt, including dependencies and earlier attempts |
| `verification` | Wall time in verification on that attempt, including worker waits and retries |
| `merge` | Preparing the batch and building the final merges, up to the timestamp on this merge |

The four times add up to the recorded wait. `Trib-Landed` also has `retries`, the part of
`queue` in which checks of the work ran and failed, alone or among other work. The remote push happens afterwards.
Requests that overtake a batch using existing evidence have zero verification
time. A batch shares elapsed time across its requests, so these observations
measure user latency and should not be summed to estimate worker usage.

To see which phase contributed most to average latency over a day, graph
the following by `phase`. Each phase has its own distribution, so adding
phase percentiles won't give the end-to-end percentile.

```promql
rate(trib_landing_phase_seconds_sum[1d]) / rate(trib_landing_phase_seconds_count[1d])
```

For checks that [report their tests](#naming-the-tests-that-failed), compare
`trib_test_flaky_runs_14d` with `trib_test_runs_14d` to see how often they fail at random.
`trib_test_flaky_seconds_14d` is the time that this took, `trib_tests` the number of tests, and
`trib_tests_muted` how many of them are muted. A figure for each test isn't there, because their
names would be too many for Prometheus. `trib tests -json` has those.

Compare `trib_queue_requests` and `trib_queue_oldest_request_age_seconds` by
state to see where work is waiting. Age starts at handover. Returned work is
out of line. Compare `trib_pool_running_jobs` with `trib_pool_slots` while
`trib_pool_waiting_jobs` is positive. Check `trib_pool_unserved_kinds` for jobs
no worker can take. Queue and pool series appear only when reported.
`trib_stage_commits_behind`, `trib_stage_state` and `trib_check_last_duration_seconds`
show stage progress and the latest run of each check in recent timings.

`trib_answer_seconds` is how long `trib serve` takes to answer, by `answer`: `page` for the
page itself, and `status`, `events`, `history`, `away`, `releases`, `manifest` (the review of a
promotion) and `tests` for what it asks for. It has every request that got past the login, also
those that failed or that somebody gave up on. The way to the browser is mostly not in it, and it
starts at zero whenever `trib serve` does. This shows the slowest answers:

```promql
histogram_quantile(0.95, sum by (answer, le) (rate(trib_answer_seconds_bucket[1h])))
```

### Tracing landings

`trib-traces-otlp` turns trib's events into [OpenTelemetry](https://opentelemetry.io) traces, so
that a landing can be looked at in Jaeger, Grafana Tempo or whatever else takes OTLP over HTTP. It
is a program of its own, next to trib's adapters. Run it anywhere with a clone:

```sh
docker run -d -p 127.0.0.1:16686:16686 -p 127.0.0.1:4318:4318 jaegertracing/jaeger:latest
trib events -json -n 5000 | trib-traces-otlp
```

That sends what the last 5,000 events say, and then exits. To keep sending each landing as it
ends, leave this running:

```sh
trib events -follow -json -n 5000 | trib-traces-otlp -new -page https://trib.example.org
```

`-new` leaves out what ended before it started. `-page` links each trace to its run on trib's page.
Landings that end while it isn't running are missing afterwards; the first command sends them too.
A landing has the same ids each time, but some servers show it twice if they get it twice.

Each piece of work is a trace, from when it was handed over until it landed, was handed back or
was dropped:

- `RUN land` is all of it. Time without anything below it is time in line.
- `held` is time that it had to wait for something, such as an approval, with the reason.
- `try` is one run of the checks, and the checks are below it. Work that was tried together has
  the same run in each of its traces, with the same `trib.run.id`, so don't add those up to find
  out how busy the workers were.

The names follow OpenTelemetry's
[conventions for CI/CD](https://opentelemetry.io/docs/specs/semconv/cicd/cicd-spans/), which are a
release candidate and can still change. What those have no name for starts with `trib.`.

| Variable | What it sets |
| --- | --- |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Where to send traces, without `/v1/traces`. It is `http://localhost:4318` if left out |
| `OTEL_EXPORTER_OTLP_HEADERS` | Headers such as a token, as `authorization=Bearer%20...` |
| `OTEL_RESOURCE_ATTRIBUTES` | What else to put on each trace, such as `deployment.environment.name=production` |
| `OTEL_SERVICE_NAME` | The name to list the traces under, instead of `trib` |

It sends JSON, and not protobuf or gRPC. If your server doesn't take that, put OpenTelemetry's
Collector in between.

## Watching from a server

`deploy/Dockerfile` keeps `trib watch` running on this repository. It needs one
variable, `TRIB_DEPLOY_KEY`: the private half of a GitHub deploy key with write
access, which reaches this repository and nothing else. It listens on no ports, unless you set
`TRIB_WORKERS`.

Checks run whatever is on main, so the container runs them as a separate user
with `-check-user`. They can't read the key, but they can read the repository and
use the network. Give the container no other secrets, and keep it off networks
with other services.

To use pull requests, set `TRIB_ADAPTER_GITHUB_TOKEN` too: a [fine-grained
token](https://github.com/settings/personal-access-tokens/new) for this repository alone,
with read-only access to pull requests. Checks can't read that either. Then add `forge:
github` to `trib.yaml`, after everything that reads it runs a version that knows the setting.

To let it promote on Railway, set `TRIB_ADAPTER_RAILWAY_TOKEN` to a project token for the
production environment. `TRIB_ADAPTER_RAILWAY_SERVICES` has the services to deploy, and is
`page,watcher` if you leave it out. For promoting from the page, set `TRIB_PAGE` to its address
and `TRIB_PASSWORD` to its password.

trib itself does hold the key. It is built into the image rather than from main,
so new code gets the key only when you deploy it. Deploy a commit you trust, and
don't redeploy on every push.

**Hearing from GitHub.** Without this, trib looks for new work every 10 seconds. With a webhook,
GitHub tells the page, and the page passes it on to the watcher over a connection that the
watcher opened, so the watcher still has no address. The watcher needs `TRIB_PAGE` and
`TRIB_PASSWORD` for that, as for promoting.

1. Make a secret, for example with `openssl rand -hex 32`. Set it as
   `TRIB_ADAPTER_GITHUB_WEBHOOK_SECRET` where the page runs.
2. In the repository's settings on GitHub, add a webhook. Its URL is the page's address with
   `/hooks/forge` at the end, its content type `application/json`, and its secret the same one.
3. Pick these events: pushes, pull requests, pull request reviews and issue comments.

While that works, trib only looks by itself every 30 seconds, and asks about pull requests every
5 minutes. If it then finds something that GitHub didn't tell it about, or the connection is
gone, it looks as often as before until it hears from GitHub again. So a message that is
lost, late or repeated does no harm. The page refuses what isn't signed with the secret.

By default it only moves tags. To land work too, start it with `tini -- trib-start
watch -land`. The key then writes to main as well. Add `-revert` or `-quarantine` to let it take out
what breaks main.

### Reading check logs

`trib-start watch` and `trib-start work` write check events as one JSON object per line.
Other messages, including output from failed checks, can still be plain text.
Set `TRIB_LOG_FORMAT=text` to keep the text summaries in the images. When you run
`trib watch` or `trib work` directly, set `TRIB_LOG_FORMAT=json` to get the events.

To count completed checks once, filter for `component=watcher` and `event=check.completed`.
Look at `stage`, `check`, `commit` and `result` (`passed` or `failed`). A failed check has
`level=error`. The watcher reports time waiting for a worker in `queue_ms`, preparation in
`setup_ms` and the check itself in `run_ms`. It reports reused passes as `check.skipped`,
cancellations as `check.canceled` and trouble running a check as `check.error`.

For a check run on another machine, find the same `job_id` in the worker logs. Each attempt
gets its own ID. When only some files matter, the worker's `commit` is the watcher's
`job_commit`. The worker reports its busiest moment during the job in
`worker.job.resources` as `peak_jobs`. When available, `cgroup_throttled_ms` covers the whole
worker during that time, so jobs that overlap can report the same throttling.

### Looking into a running trib

If `trib watch`, `trib work` or `trib serve` is slow, stuck or takes more memory than it should,
ask it what it is doing. Run this in its clone, which is `/srv/repo` in the images:

```sh
trib profile goroutines                       # what everything in trib watch waits for, as text
trib profile cpu -for 30s > cpu.pprof         # then go tool pprof cpu.pprof
trib profile heap -of serve > heap.pprof      # what holds memory
trib profile trace -for 10s > trace.out       # then go tool trace trace.out
```

A trace shows each check and each git command by name, under user-defined tasks and regions.
A profile that nobody asks for costs nothing, and it doesn't need a restart.

Profiles say a lot about a program, so they aren't on the page or on any port. trib offers them
at a socket in `.git/trib`, which only the user that runs trib can open. Checks that run as
another user can't.

### For your own project

`deploy/Dockerfile` is made for trib's own repository. For another one, use the published
images. They have no project's tools or caches in them:

| Image | What for |
|---|---|
| `ghcr.io/jonnii/trib` | `watch`, the default, or `serve` for the page |
| `ghcr.io/jonnii/trib-worker` | running the checks, see [Running checks on other machines](#running-checks-on-other-machines) |

`ghcr.io/jonnii/trib` can also look after [several projects](#several-projects) with `host`.
Otherwise the images take the variables described here, and `TRIB_REPO`, the address of your repository. Run
checks on a worker, since the first image has only git.

The worker installs what your `mise.toml` asks for, with [mise](https://mise.jdx.dev), when a
check first needs it. So `go test ./...` finds the right Go, even if the check never mentions
mise. A check that declares its `files` has to include `mise.toml` for that. The image also
has a C compiler, Python and the usual tools for unpacking and downloading. If you
need more, such as a database, build an image from it:

```dockerfile
FROM ghcr.io/jonnii/trib-worker:latest
RUN apt-get update && apt-get install -y --no-install-recommends postgresql
```

Checks run as the user `checks`, without root. They don't get the container's variables. If
your tools need some, name them in `TRIB_ENV`, such as `TRIB_ENV="RUSTUP_HOME CARGO_HOME"`.
`TRIB_WITH` wraps shell checks with `mise exec --` in this image. A `mise:` check
already loads the tools and environment, so the worker skips that exact wrapper.
Custom wrappers still run. Workers receive the expanded command over the existing
protocol. Older workers with the default wrapper may load mise twice.

Allow for tool downloads on a cold worker. Mise can install the whole tool list,
including development tools. A project with a Cargo-backed tool may need Cargo in
its worker image. The checks user can reuse installed tools on the same worker.
Each worker needs its own tools and each check must prepare its own project dependencies.

### The image for trib itself

The image comes with this repository's build cache already filled, because a new
container would otherwise compile Go's standard library during its first check.
What checks leave behind lasts until the container restarts.

The same image shows the page if you start it with `tini -- trib-start serve`. It
listens on `PORT`, or 8080, and also needs `TRIB_PASSWORD`. Run it as a separate
container from the watcher. It never writes to the repository, so give it a
read-only deploy key.

It is also a [worker](#running-checks-on-other-machines) if you start it with `tini -- trib-start
work`. That needs no deploy key, only `TRIB_WATCHER` for the address, and
`TRIB_WORK_PASSWORD`. `TRIB_TAKE` and `TRIB_MOST` say what it takes. Set `TRIB_WORKERS` on the
watcher to the address to listen on, such as `:7338`, and the same password. To have more workers
when there is work for them, set `TRIB_SCALE` there, such as `1-2`, and `TRIB_ADAPTER_RAILWAY_WORKER`
to the name of the worker's service.

## Several projects

`trib host` looks after any number of repositories from one place, with one page for all of them:

```sh
export TRIB_PASSWORD=...                      # at least 20 characters
docker run -d --name trib -p 8080:8080 -v trib:/data -e TRIB_PASSWORD ghcr.io/jonnii/trib host
```

Open it and add a project by its address. For each one you get:

- its own page, with a list on top to go to another one
- a command that starts a worker for it on any machine with Docker
- a switch for landing. It is off at first, so trib checks main and moves the tags, and nothing else

Checks never run on the host itself, so a project needs a worker before anything happens. Workers
connect to the page's address, so they can be anywhere. A worker has the password of one project,
and can't reach another one. It says how a check goes in many short calls, so a proxy on the way
that cuts off long ones does no harm. `trib init` in a repository drafts its `trib.yaml`.

**On Railway.** Make a service from the image `ghcr.io/jonnii/trib`, with `tini -- trib-start host` as
its start command, a volume at `/data`, a public domain for port 8080, and the variables
`PORT=8080` and `TRIB_PASSWORD`. Half a gigabyte of memory is plenty, since it runs no checks. A
worker can be a second service from `ghcr.io/jonnii/trib-worker`, with the two variables from the
command that the page shows.

Each project runs as its own `trib watch` and `trib serve`, so one that breaks leaves the others
alone. Settings and clones are in `/data`, or in `-dir` for `trib host` without the image. Keep that
folder: the workers' passwords are made from a secret in it. `TRIB_PROJECTS`, such as
`one=https://example.com/you/one.git two=...`, adds projects at the start.

Everybody with the page's password can see and change all projects.

**Repositories on GitHub.** "Connect an account" on the page makes a GitHub App that belongs to you
or your organization, and you choose which repositories it can see. Then you pick one from a list.
trib gets a login for each project that works for an hour and for that repository only, and GitHub
tells trib about pushes and pull requests at once if it can reach the page. The app may write code
and workflows, because landing does that, and read pull requests and comments. Its key stays in
`/data`. If a rule on GitHub protects main, let the app bypass it before you turn landing on.

Without that, a host reaches public repositories, and with `TRIB_DEPLOY_KEY` whatever that key opens.
GitHub takes a deploy key for one repository only. Outside the image, start it with
`trib host -connect github`, with `trib-connect-github` on the `PATH`. For a GitHub of your own, see
[GitHub Enterprise](#github-enterprise).

## Running checks on other machines

By default checks run where `trib watch` runs, and for a small project that is enough. With
workers, `trib watch` only coordinates: it merges, keeps the queue and moves tags, and every
command in `trib.yaml` runs elsewhere, including the runs that look for what broke.

```sh
# Both need the same password, of at least 20 characters.
export TRIB_WORK_PASSWORD=...
trib watch -land -workers :7338                                  # needs a key that can push
trib work -for http://watcher.internal:7338 -take fast=2,soak=1  # in a clone, or after git init
```

**What a worker takes.** The kind of a check is the stage it is for. `-take fast=4,soak=3 -most 5`
runs up to four checks of `fast` and three of `soak`, and never more than five in all. `other=1`
stands for the stages that it doesn't name. Without `-take`, a worker takes everything, as many
at once as the machine has cores. When there is a choice, checks that somebody waits for go
first, and those of earlier stages before later ones. Within a stage, checks that usually take at
most a quarter as long as its longest one go first, so a file that isn't formatted shows in
seconds. The others start with the longest, which gets all of them done soonest. A soak that is under way isn't stopped for
that, so leave room: with the numbers above, two places are never taken by soaks.

**Slow checks and landing.** While a worker runs checks that work has to pass to land, it gets
none of a later stage, since those would slow each other down. If all workers are busy with later
stages, one of them stops that, and it starts over when there is room. Work that nobody waits for,
such as checking again from nothing, also makes room for any other check, and later stages make room
for the checks of an [environment](#stages-and-environments). After 10 minutes of giving way, a check
runs next to the others. With two workers, both kinds go on at once. Checks of an environment are
short, so it is best if they never wait for a slow one: `-take fast=2,soak=1,other=1 -most 3`.

**What the jobs on a worker share.** They have one clone, one home directory and so the caches of
the build tools. Each has its own checkout and its own `TMPDIR`. `TRIB_SLOT` is a number from 0 that no
other job on the worker has at the time, for checks that need a port or a database.
[What stays between runs](#what-stays-between-runs) stays on each worker, and a check goes back to
the worker that ran it last if no other one has less to do.

**What it needs.** Workers connect to `trib watch`, so they can come and go. They fetch commits
from it too, with git, so they need no access to the remote and no key. That way they
also get merges that are being checked and are on no branch yet. They can't push anything.
The connection isn't encrypted. Keep it on a private network, or put something in front
that speaks HTTPS. Use `-check-user` on workers for the reasons [above](#watching-from-a-server).
Whoever has the password can read the repository and say that a check passed, so checks don't
get to see it.

**Stopping a worker.** On SIGTERM it takes no more work and stops when it has finished what it runs.
A second SIGTERM, or Ctrl-C, stops it at once, and then another worker gets its jobs. Whatever runs
it should wait for that: on Railway, set the service's draining time, such as 600 seconds.

**When a worker goes away,** or says nothing for 30 seconds, another one gets its job. A job
that did that to two workers counts as failed, since it may be why. If no worker takes a kind of
work, it waits, and `trib watch` never runs it itself. `trib status` shows the workers, what they
run and what waits, and so does `queue.worker.pool` in `trib status -json`.

[![Four workers with what each one runs, for how long, and a check that waits for a place](doc/src/assets/demos/workers.png)](doc/src/assets/demos/workers.png)

**As many as there is work for.** `trib watch` can start and stop workers through an
[adapter](ADAPTERS.md#workers):

```sh
export TRIB_ADAPTER_LOCAL_WORKER='trib work -for http://localhost:7338 -take fast=2'
trib watch -land -workers :7338 -scale 1-4 -scale-with local
```

When a check that somebody waits for has had no room for 15 seconds, there will be more workers,
up to four here. After 5 idle minutes, trib goes straight back to the minimum. Give each worker
a setup that takes every kind of work, or keep one that does running yourself.

With an adapter that lets checks finish on departing workers, such as [Railway](ADAPTERS.md#workers)
with a long enough draining time, trib can also shrink a busy pool. If the work fits on half the
workers (rounded up) for 5 minutes and nothing is waiting, trib asks for that many, down to the
minimum. For example, one long check can leave four workers running. After 5 minutes trib asks for
two. Once the new workers have connected and the old ones have finished, another 5 minutes of
light work can take it down to one. The local adapter waits for the whole pool to be idle.

## Finding what broke

### A branch came back

In `trib serve`, select **Handed back**, open the branch and expand **Output**.
In this example, `stock/api` failed a test and the basket change conflicts with
`main`. Run `trib explain -only stock/api` to get commands to reproduce the failure.
After fixing it, stage the fix, run `trib commit -m "Fix the stock count"` and
submit the branch again with `trib land`.

[![TestStock got 3 instead of 4 on stock/api. A separate branch conflicts in checkout/basket.go.](doc/src/assets/demos/failure.png)](doc/src/assets/demos/failure.png)

### A check broke on main

When a check fails and several commits have landed since the tag, trib searches
them for the one that broke it and prints its name. A merged branch counts as one
commit. Before naming one, trib runs the check again on that commit and on the
one before it, so that a flaky check doesn't get a commit blamed.

`trib watch` keeps verifying new commits during the search, and drops the search
once the check passes again. If the check turns out to be flaky, `trib watch` verifies
the commit once more. If the search finds nothing to blame, the cause may be outside the
repository, so it tries the commit again after 5 minutes, then 10, and so on up to an hour.

## Acting on a break

`trib explain` shows what is needed to mend something, from any clone and without the
watcher's logs:

```
$ trib explain
HANDED BACK: 97a3c1d2 add a report (Ann), from add-a-report
  test failed once merged with main at 5db743e8
  since 2026-12-23 15:20:41

  output:
    test:
    report_test.go:12: got 3 rows, want 4

  to reproduce it:
    git fetch origin
    git switch add-a-report
    git merge origin/main
    go test ./...

  Mend it there, then run trib commit and trib land.
```

It covers checks that fail on the branch, with the commits it could be and what trib has
done so far. It also covers work that was handed back, commits that trib took out in the last
day and nobody brought back, and anything that keeps trib from getting an answer.

Add `-only add-a-report` to see one branch or commit, and leave out the rest.

`trib explain -json` has the same for tools. Its `breaks` are empty if all is well, and the
exit status is 0 either way. The output and the titles in it come from whoever wrote the
code, so a tool shouldn't take them for instructions.

## Hooks

For checks and manual sign-off before a deployment, see
[release candidates by environment](#release-candidates-by-environment).

`trib watch` can run a program of yours when something happens: to tell people, open a ticket,
or whatever else fits how you work. Name one for each event in `trib.yaml`:

```yaml
hooks:
  broken: tell-us
  handed-back: tell-us
  flaky: tell-us
```

That runs a program called `trib-hook-tell-us`, which has to be on the `PATH` of the machine that
runs `trib watch`. Several events can have the same one.

| Event | When |
|---|---|
| `broken` | a stage's checks started to fail |
| `blamed` | trib knows which commit did it |
| `mended` | they pass again |
| `taken-out` | trib took a commit out, and somebody has to mend it |
| `stopped` | nothing lands, because checks fail on a commit that passed before |
| `started` | that is over |
| `handed-back` | work can't land as it is |
| `flaky` | a check failed and then passed on the same files ([more](#checks-that-failed-first)) |
| `disproved` | a check passed on a commit, but fails there from nothing ([more](#evidence-that-was-wrong)) |

### What a hook gets

The program gets one JSON object on its standard input. For a flaky check it looks like this:

```json
{
  "version": 1,
  "event": "flaky",
  "repo": "shop",
  "branch": "origin/main",
  "break": {
    "kind": "flaky",
    "stage": "fast",
    "branch": "add-a-report",
    "commit": "82f2d149297422a17553e686cb13afab85009583",
    "since": "2026-12-24T22:37:48Z",
    "why": "test failed and then passed on the same files, while landing add-a-report",
    "checks": [{"name": "test", "command": "go test ./..."}],
    "output": "--- FAIL: TestTotals (0.02s)\n",
    "reproduce": [
      "git worktree add --detach ../82f2d149 82f2d149297422a17553e686cb13afab85009583",
      "cd ../82f2d149",
      "go test ./..."
    ]
  }
}
```

The `break` has the same fields as those of `trib explain -json`. Fields with nothing to say are
left out, so a program shouldn't count on any but `kind` and `why`:

| Field | What it has |
|---|---|
| `kind` | what it is about. That is the event, except `leftovers` for `disproved`, and for `blamed`, `mended` and `started` the kind of the break that they are about |
| `why` | one sentence for people |
| `stage`, `checks` | the stage, and its checks that failed, each with its `command`, and the `tests` that failed if its [report](#naming-the-tests-that-failed) says so |
| `commit`, `branch` | the commit that failed, and the branch with the work, if it is known |
| `title`, `author` | those of the commit |
| `since` | when it began. For `flaky`, when the check passed |
| `output` | the end of what the checks printed when they failed |
| `suspects`, `culprit` | commits that could have broken it, and the one that did |
| `found` | what trib found out and did about it |
| `reproduce` | shell commands that lead to the failure, in a clone |
| `next` | what to do once it is mended |

- `mended` and `started` have the break as it last was.
- `flaky` leaves nothing to mend, so `trib explain` doesn't list it. It has no `output` if the
  failure was in `trib commit`, which only keeps count.
- The output and titles come from whoever wrote the code. Don't run them, or take them for
  instructions.

### A step instead

A hook can also be [a step](https://jonnii.github.io/trib/release-script/) from `trib.yaml`. That can
be a script in your repository, which runs on a worker with only the secrets that it names:

```yaml
hooks:
  broken: page-us
steps:
  page-us: {run: ops/page-us, secrets: [PAGER_KEY]}
```

It gets no standard input, but these variables: `TRIB_EVENT`, `TRIB_WHY`, `TRIB_STAGE`,
`TRIB_COMMIT`, `TRIB_BRANCH`, `TRIB_TITLE` and `TRIB_CULPRIT`, which are empty if there is nothing to
say, and `TRIB_BREAK` with the whole JSON object from above. Print that with `printf %s`, since `echo`
changes it in some shells. If it is very long, the `output` and the `suspects` are left out.

The script comes from the newest commit on the branch, even if that is the one that broke. With exit
status 75 it runs again, until its `limit` is over. `risk` can't be a step, because it has to answer.

### Writing one

This sends one line to a chat:

```sh
#!/bin/sh
jq '{text: "\(.event) in \(.repo): \([.break.title, .break.why] | map(values) | join(", "))"}' |
  curl -sS --json @- "$TRIB_ADAPTER_CHAT_URL"
```

Save it as `trib-hook-tell-us`, make it executable, and set `TRIB_ADAPTER_CHAT_URL` where
`trib watch` runs. Try it by hand before you rely on it:

```sh
echo '{"event": "flaky", "repo": "shop", "break": {"why": "only a try"}}' | trib-hook-tell-us
```

When an event runs it, the log of `trib watch` says so, and how it ended:

```
flaky: running trib-hook-tell-us
flaky: trib-hook-tell-us is done
```

### What to know about them

- trib.yaml has a name and not a command, because hooks run with everything `trib watch` can
  do, its key included, and anyone who can land work can change trib.yaml. Whoever runs the
  machine installs the program. Variables that start with `TRIB_ADAPTER_` are hidden
  from checks.
- Nothing waits for a hook. If it fails or isn't installed, the log says so and work goes on
  landing. It can run for an hour, and four can run at once, in any order.
- Each event runs its hook once at most. After a restart, `trib watch` also tells of what
  happened while it was down, if nobody had checked that yet. What was known by then isn't told
  again, so what others had found out meanwhile is missed. `trib explain` still shows what is broken, and
  `trib times` which checks are flaky.
- It starts in trib's own clone. To change files, make a checkout elsewhere.
- If a hook hands over work, that can come back and run the hook again. Keep count.
- A `trib watch` from before `flaky` and `disproved` refuses a file that names them, unless you
  add `optional: [hooks.flaky, hooks.disproved]`. See [settings that an older trib doesn't
  know](#settings-that-an-older-trib-doesnt-know).

What it runs is up to you. trib doesn't know or care whether that is a script, a service or
an agent.

### Saying how risky work is

What makes a change risky is different for every team, so trib doesn't judge that. A program
of yours can:

```yaml
hooks:
  risk: rubric
```

trib then asks `trib-hook-rubric` about work that is handed over, once for each commit. Unlike
the other hooks, this one has to answer. It gets one JSON object on its standard input, with
up to 100 pieces of work, and starts in a clone that has the commits:

```json
{"version": 1, "event": "risk", "repo": "shop", "branch": "main", "head": "4f1c…",
 "work": [{"commit": "9ab2…", "branch": "faster-checkout", "title": "Retry failed payments",
           "author": "Kim", "files": ["payments/retry.go"]}]}
```

It prints what it makes of them:

```json
{"work": [{"commit": "9ab2…", "level": "high", "reason": "changes payments", "alone": true}]}
```

- `level` can be any short text, and `reason` is optional. `trib status` and the page show
  them, and nothing else depends on them.
- With `alone`, the work is tested by itself, so that it can't sink a batch of safer work if
  it fails. It still lands by the same rules, and at the same place in line.
- Work waits up to 10 seconds for its answer, and is then tested as usual. If the program
  fails, isn't installed, takes over 2 minutes or leaves a commit out, that is what happens
  too. After a failure trib says so in the log and asks again 5 minutes later.

## Fixing what broke

With `trib watch -land -revert`, trib also takes the culprit out again:

```
$ trib status
origin/main is at 7d1e02b4 add a report
fast: tag at 3f2a9c1e, 3 commits behind
  7d1e02b4 failed; trib explain has the output and how to reproduce it
  broken for 21s
  failed   test
  test: broken by 5db743e8 cache the totals (Ann)
  test: reverting it
```

It first runs the check without the culprit. If that passes, the revert lands like
other work does, but ahead of the queue. A revert is one commit, and keeps whatever
landed after the culprit. A culprit that a later stage finds is reverted on the branch
too, and has to pass the first stage to land.

trib leaves it to you, and says why, if

- the revert conflicts with something newer,
- the check fails without the culprit too, or
- the culprit is itself a revert that trib made.

It tries each culprit once and never reverts the same commit twice, so it can't go
round in circles. It doesn't touch commits because of a stage with an `environment`.

To bring reverted work back, run `trib land` on its branch. Git counts the work as
merged already, so trib stops and prints the commands that put it back. Fix it, then
land it again.

## Landing work while main is broken

A revert has to wait for the culprit, and nothing lands until then. With `trib watch
-land -quarantine`, trib quarantines everything that could be the culprit, carries on
without it, and sorts that out afterwards:

```
$ trib times
fast was broken
  commit    lasted  checks  end                                                       why
  94f4cbb7  1.72s   test    trib quarantined 3 commits and put 2 back, kept 5846958e  4 waiting to land, and 3 commits could have broken it
```

1. It adds a commit to main that brings back the files of the last verified commit.
   Those have passed already, so work can land again right away. Nothing is rewritten,
   and everyone's branches still merge.
2. On the side, it finds the commits that break the check, on top of what main has now.
   There can be several.
3. It puts the others back in one merge, through the queue. Those that broke the check
   stay in quarantine, and so do commits that conflict without them. `trib status` and the page
   say which and why.

So good commits can be missing from main for a few minutes. Work that needs one of them
is held until they are back, instead of handed back.

What trib does depends on the situation. It takes the first of these that fits:

| Response | When |
|---|---|
| Stop the line | the last verified commit fails too, see below |
| Try again | the check hasn't failed twice yet |
| Quarantine | work is waiting to land; needs `-quarantine` |
| Revert | one commit is to blame; needs `-revert` |
| Leave it to you | anything else |

`trib times`, the page and `trib status -json` show which one it chose and why. trib doesn't
know whether undoing a commit is safe, for example after it has changed a database. If
that matters on your branch, leave both flags off.

It never quarantines anything if more than 32 commits are unverified, while a check is known to have
passed when it shouldn't, or for a failure in a later
stage, since that doesn't stop work from landing. Nor can it before any commit has passed,
since there are no verified files to go back to. Until main passes for the first time, work
that fails because main is broken is handed back. If main breaks again before a
quarantine is over, the new suspects join it.

To bring back what stays in quarantine, fix it on a new branch. If it came from a branch that
landed, run `trib land` there: it prints the commands that put the work back.

`trib times` and the page list how long each stage was broken and what ended it,
whoever fixed it. The time starts when trib first sees a check fail.

## When the environment breaks

A check can fail because a disk is full or a service is down. Then every commit fails, and
none of them is to blame. A check that notices can [say so](#checks-that-couldnt-tell). Many
don't, so before trib quarantines a commit, or hands work back for a
failing check, it runs that check on a commit that passed before. If that fails too, twice,
the line stops.

Work waits for that answer beside the line, and what is behind it gets checked meanwhile.
`trib land` prints what failed right away. If several checks failed, trib only runs the one
that is usually the quickest: if it passes, the work is to blame for that at least. If it
fails and then passes, the environment may just have recovered, so the work is tried again.

When the line stops, `trib status` says so:

```
$ trib status
queue: 3 waiting to land
  the line is stopped: test now fails on 5db743e8, which passed before, so the cause is probably outside the repository
  stopped for 40s; it starts again by itself once that passes, next try at 14:02:10
```

While it is stopped, nothing lands, and nothing is quarantined, reverted or handed back.
Work stays queued. trib tries the same commit again after 10 seconds, or as often as
`-every` says, and waits twice as long each time, up to 5 minutes. Once it passes, trib
verifies main again and carries on.

If it takes a change to the repository, such as a newer version of something that
disappeared, hand that over as usual. trib tries work that is handed over during a stop
once, and lands it if it passes.

The page and `trib explain` say that the line is stopped, and the hooks `stopped` and
`started` hear about it. This needs no flag besides `-land`. It is about the first stage
only: a later stage that fails doesn't stop work from landing.

## Trying the queue under load

`go run ./load` shows how the merge queue copes when many agents hand over work at
once. It copies the repository to a temporary directory, runs `trib watch -land` on the
copy, and lets made-up agents land branches there. Some of them conflict or fail, and
are mended and handed over again. It prints `trib times`, how long the agents waited
and how often the check ran. It exits with status 1 if something broken reached main,
or something got lost.

```
go run ./load -agents 30 -check 5s             # 1 in 10 fails, and 1 in 10 conflicts
go run ./load -flaky 15 -broken 0 -conflict 0  # nothing should be handed back
go run ./load -break-after 10s -over 30s       # someone breaks main on the way
go run ./load -break-after 5s -beside 4 -watch -quarantine  # and pushes good commits with it
go run ./load -down-after 5s -down-for 30s     # the environment breaks, so the line has to stop
go run ./load -parts 4 -evidence               # four checks, and agents that run them first
go run ./load -parts 4 -evidence -declare      # the same, but each check declares its files
go run ./load -trib path/to/another/trib       # compare with another version
```

Nothing reaches the repository it copied, or that one's remote.

### Comparing queue policies

`go run ./load/queue` replays the same arrivals with different orders and rules for
starting one batch ahead. These are experiments. The flags only affect the model.

```
go run ./load/queue -interval 4 -batch 32 -limit 3
go run ./load/queue -interval 4 -batch 64 -floor 6
go run ./load/queue -interval 0 -changes 68 -batch 0
trib bottlenecks -json > /tmp/trib-timings.json
go run ./load/queue -timings /tmp/trib-timings.json -interval 4
```

The model defaults to a ceiling of 64 and a floor of six. With `-timings`
it uses successful median times for this repository's fast checks,
rounded to whole seconds with a minimum of one. It needs a sample for each.
It accepts both the combined static analysis job and the older separate
vet and lint checks.

The interval is the average number of seconds between requests. Zero sends them all
at once. A batch size of zero lets all waiting work land together. Each row uses
the same seeds. Compare the wait from arrival to landing, especially the 95th
percentile for large changes (500 lines), with the worker seconds spent per change.
Finish time is the average time until the last request lands.

- `fifo` takes requests in arrival order. `small` prefers fewer lines. The bounded
  orders prefer fewer lines, an older base, or the least additional check time in
  the batch so far. At most `-limit` younger requests can land before a waiting
  request. Work in the same batch lands together.
- `off` waits for the current batch to land. `eager` starts a successor as soon as
  one request is ready. `fixed` waits for `-floor` requests, and `full` for a full
  batch. `median` and `mean` use the last 20 completed batch sizes, rounded up and
  at least `-floor`. These thresholds never hold up the front of the queue.

All requests in this model are eligible and merge cleanly. Each batch runs the
union of the affected checks once, with fixed durations for four engine checks,
one page check and four shared checks. The successor can use spare slots. Size
and base age vary independently of the files changed. Git takes no time and
checks always pass. Use `./load` or the engine simulator to exercise the actual
watcher, including what it does when checks fail.

### Comparing evidence strategies

Use `-evidence` to give the same changes to five policies. To repeat the
comparison with the [sample workload](load/queue/testdata/README.md), run

```sh
data=load/queue/testdata
go run ./load/queue -evidence -trace "$data/changes.json" -timings "$data/timings.json" -keep-tip
go run ./load/queue -evidence -trace "$data/changes.json" -timings "$data/timings.json" -keep-tip -stop-at 4
go run ./load/queue -evidence -timings "$data/timings.json" -keep-tip -changes 100 -seeds 100 -coverage 70 -shared 95 -interval 5
```

- `branch` checks each change on its original base.
- `latest` checks it on what had landed when the agent started checking.
- `predict` also includes earlier work already handed over, even if still being
  checked. The agent can't see work handed over in the same second or later.
- `narrow` gives each of the four engine checks its own inputs. A change to
  one part runs one check. Shared changes still need all four.
- `narrow+predict` combines narrower inputs with queue prediction.

Every edit adds unique content. Evidence matches only if the agent checked
exactly the edits affecting that check in the final batch. Requests land in
handover order with the given `-batch` and `-slots`, one batch at a time.
Agents run affected checks in parallel before handover. `-timings` uses the
commit median for agents and the usual duration for landing, falling back to
the latter for missing commit times. Without timings both use the built-in
durations. `-keep-tip` pays for a second pass in parallel where an agent checks
different inputs from the original tip. `-stop-at 4` sticks to the tip for a
check with four or more known pending edits affecting it.

For generated work, `-interval` controls when changes are ready for checking.
`-coverage` is the percentage with agent checks (default 100), and `-shared`
is the percentage of engine changes touching all four parts (default 50).
A fixed `-trace` supplies these choices instead.

**Reuse** is the share of affected landing check time saved by evidence.
The dashboard also counts checks whose files never changed. **Clear** counts
batches needing no checks. **Miss/tries** counts unused predictions out of
checks on different inputs from the branch. **Waste** is their share of
agent seconds per change, already included in the total. **Wait p95** starts
at handover and **end p95** starts when the edit was ready to check.
The model assumes enough agent capacity, no merge conflicts, no failures,
no withdrawals and no cost to prepare a merge. Compare policies on the same
workload before testing a change with real workers.

## Simulating many clients

`go run ./load` measures how fast the queue is. The simulator asks something else: does
everything end up right, whatever happens on the way? Each simulation has a handful of
made-up clients that share a repository for half an hour or so, with a real `trib watch`
and `trib land`. What happens is random: they make conflicting changes, break things,
stack branches, change work that is queued, push straight to main, or never come back. The
network fails, checks are flaky or can't tell, the environment breaks, and the watcher gets killed in the
middle of a push. In half of the simulations, workers run the checks, and
those stop, crash, get slow, or can't be reached for a while. Some runs let the watcher
start more workers when checks wait and stop them again after five idle minutes. The
minimum can be zero, so the next check has to wake the workers up again. A request to
change the number of workers can fail, be refused, or lose its reply after it succeeds.
Workers can take several minutes to start or run out of disk space during a check.
Half of the simulations have a production, some with a staging in front of it. Somebody
promotes what trib offers and now and then goes back, while others put hotfixes on top of
what runs there. Some of those skip checks, are broken, or conflict with main, and then
main needs them in another form. In half of those, hotfixes have rules of their own, and
somebody has to answer for each. Deployments take a while and can fail.

```
go test ./internal/engine -run '^TestCombinedSimulation$' -v    # six stack landing schedules
go test ./internal/engine -run '^TestCombinedSimulation$' -sim.seed 3 # replay a conflicting push
go test ./internal/engine -run TestSimulation -v                # a few, as part of the tests
go test ./internal/engine -run TestSimulation -v -sim.for 10m   # as many as fit in 10 minutes
go test ./internal/engine -run TestSimulation -v -sim.budget 1m # the same, but stop in the middle of one
go test ./internal/engine -run TestSimulation -sim.seed 7       # one, and all that happened in it
```

Add `-sim.report /tmp/seeds.jsonl` to record each seed's coverage, failures,
real elapsed time (`elapsed_ns`) and Git costs by command (`git`). The process counts and
CPU nanoseconds cover the same Git commands as `-git.callers`. Setup and independent
checks that invoke Git directly are outside those counts. Compare seeds with the
same work and parallelism.

It has to settle within a few hours, on its own clock, and then:

- main has every line of all work, once, and nothing that was taken out
- main was never rewritten, and trib never pushed something broken to a good main
- the tags were only ever on commits that are good
- nothing is queued, held or in quarantine any more, and nothing landed twice
- production runs the end of main, only ever got what passed its checks or is a hotfix that
  says what it skips, and never lost a hotfix to something newer from main without it
- no work was handed back, reverted or left in quarantine without something wrong with it,
  unless checks were flaky, or main was broken before any commit had passed

The code base is made up too: lines that define a symbol, use one or are a bug. So the
simulator can tell by itself what is good, and doesn't have to believe trib.

It takes about a second per simulated minute or less, because the clock jumps to the next
thing that happens. Checks take no real time, only git does. The same seed gives the same
simulation, so a failure prints the command that repeats it. With workers or a production,
several things happen in the same moment and their order can differ, so it may take a few
tries. The log of the one that failed is kept.

## Developing trib

Install [mise](https://mise.jdx.dev), review and trust this checkout with
`mise trust`, then run `mise install` for the pinned Go and golangci-lint.
Run `mise tasks` to list the tasks. Use `mise run check` to check your working
tree before staging. Keep using `script/trib commit` to verify the staged files
and record evidence.

| Command | What it does |
| --- | --- |
| `mise run build` | Build the CLI and adapters in `.bin/` |
| `mise run compile` | Compile all packages without writing binaries |
| `mise run fmt` / `mise run fmt:check` | Format Go files or list those that need formatting |
| `mise run vet` / `mise run lint` | Vet or lint the full tree |
| `mise run lint:changed` | Lint changes since the branch split from `origin/main` |
| `mise run test` | Run all Go tests |
| `mise run test:engine:2` | Run just the second engine shard (1 through 4) |
| `script/profile-engine` | Time all four engine shards together and show the longest and last tests (Python 3.11+) |
| `mise run test:packages` | Run Go tests outside the engine package |
| `mise run test:scripts` | Run the Python tests for repository scripts |
| `mise run soak` | Run two simulations at a time for 75 seconds starting with the current hour's seed |

Run `script/lint` to check Go changes since the branch split from
`origin/main`. Pass a different base to check just one part of a stack,
or `--all` to check the full tree without Git history. The script uses
mise when available and falls back to building the same linter with Go.
The fast stage runs `script/lint --all` on every candidate tree.

For the documentation site, see [Building the docs](doc/README.md).

TRIB's worker image links its bundled tools into mise for the `checks` user.
When updating Go, change `mise.toml`, `go.mod` and both Dockerfiles under
`deploy/` together. Keep golangci-lint in sync in `mise.toml`, `script/lint`
and `deploy/Dockerfile` so workers can start without downloading tools.

Build the current checkout with `go build ./apps/trib`. The module root also
runs the same CLI so existing install commands keep working. Command parsing
lives in `internal/cli`. Both the CLI and the web server in `internal/server`
use `internal/engine` for verification, landing, and repository status.
The server embeds its assets from `internal/server/web`.

For the agent workflow, including Stackit worktrees and the Git fallback,
see [AGENTS.md](AGENTS.md).

Use `script/trib` in place of `trib`. It builds the version at
`confidence/fast`, the last one to pass, so a broken change can't approve itself.

The launcher needs Python 3. It shares the CLI and adapters across worktrees in
`$XDG_CACHE_HOME/trib/bin/<commit>` (by default `~/.cache/trib/bin/<commit>`).
Each run removes versions unused for seven days. Older checkouts may still
use their own ignored `.bin` directory. Go manages its module and build caches
separately.

To limit Go build cache growth on a development machine, run
`git config --local trib.goCacheGiB 15` in this clone. Its worktrees share
the setting. Before `script/trib commit` or `script/trib run`, at most once
an hour, the launcher removes the oldest regular build artifacts until they
fit the target or only files used within three hours remain. This affects
other projects sharing that Go build cache. It leaves downloaded modules,
cached executable directories and fuzz inputs alone. To disable trimming,
run `git config --local --unset trib.goCacheGiB`.

Work on trib goes through its own queue. Commit with `script/trib commit`, then run
`script/trib land` on your branch. Run `git fetch origin tag confidence/fast --force`
first if your clone doesn't have the newest version.

### The Git protocol

Run `trib status` to refresh a clone, then inspect the local copies with Git.
For a repository with a queue on `main` and a stage called `fast`, try

```sh
git for-each-ref --format='%(refname) %(objectname:short)' refs/trib
git show refs/trib/queue/main:report.json
git log -1 --format=%B refs/remotes/origin/main
git log --first-parent --format=%s refs/trib/passes/fast
```

A ref may be absent until its first update. A report is a commit with a
single file, `report.json`. Read the tip for the latest state. Only the
event log and pass history below need a walk through earlier commits.

| Ref | Who writes it and what it points to |
| --- | --- |
| `refs/tags/confidence/<stage>` | The verifier marks the commit that passed the stage. |
| `refs/tags/env/<stage>` | The watcher records the commit it observed running. |
| `refs/trib/passes/<stage>` | The verifier records earlier passes as commit IDs in commit subjects. |
| `refs/trib/branches/<branch>` | Each clone mirrors a remote branch here on fetch. These copies stay local. |
| `refs/trib/announcements/<branch>` | The client records `Trib-Start` or `Trib-Drop` on an empty commit whose parent is the branch tip. Where only branches can be pushed it uses `refs/heads/trib/requests/@announce/<branch>`. |
| `refs/trib/requests/<target>/<branch>` | The client submits a marker commit whose only parent is the requested tip. |
| `refs/trib/queue/<target>` | The watcher reports the current attempt and recent decisions. |
| `refs/trib/workers/<target>` | The watcher advertises its capabilities and activity to clients. |
| `refs/trib/live/<stage>` | The verifier reports progress and recent results. |
| `refs/trib/events/<target>` | The watcher publishes batches of events and periodically compacts the history. |
| `refs/trib/hotfixes/<stage>` | The watcher reports hotfix activity for the stage. |
| `refs/trib/promote/asked/<stage>` | The client publishes the latest promotion request. |
| `refs/trib/promote/done/<stage>` | The watcher reports promotion attempts and their outcomes. |

#### Following a landing

1. The client pushes the work and a request. A slash in the target name
   becomes `%2F`. A client restricted to branches can put the marker under
   `refs/heads/trib/requests/` with the same suffix.
2. The watcher checks the proposed merge with the target. The marker ID
   identifies the attempt. Its parent supplies the work to merge. A later
   push to the work branch can invalidate the request.
3. The watcher rechecks the requests and pushes the target update, marker
   removals and associated reports and events atomically. The target must
   fast-forward. A lease on each marker prevents deleting a replacement
   request. A lease on the event log protects concurrent appends.
4. If the push loses its reply, the watcher fetches again. If the target
   already contains the merge, the landing succeeded. The merge carries
   a `Trib-Landed` trailer so clients can find it after the marker is gone.

#### Following verification

A `Trib-Evidence` trailer records a passing check. Its key depends on the
check inputs and command, so a reworded commit can reuse the result.
The confidence tag gives the current answer. When moving an existing tag,
the verifier records the displaced commit in the pass history in the same
atomic update. It checks the expected old values of both refs. A watcher
can read a repository that has a confidence tag and no pass history.

### Measuring verification cost

Run these from the repository root. The first measures JSON encoding, decoding
and replay, and log compaction in memory. The second runs real agents and a
watcher in a temporary copy with simulated checks and network delay.

```sh
go test ./internal/engine -run '^$' -bench '^BenchmarkEvents$' -benchmem -count 5
go run ./load -agents 5 -each 4 -seed 1 -check 1s -latency 50ms
```

Compare revisions on the same idle machine with the same Go version, seed and
flags. Record the commit and keep the raw output for each run. Compare repeated
runs before interpreting a change. The load command includes time spent mending
work in its wait percentiles. With fewer than 100 landings p99 is the longest
wait. Simulation minutes use a virtual clock and do not measure throughput.

### Extended verification

The nightly GitHub workflow runs a ten-minute simulation on main and takes
five samples per event benchmark. It retains logs and reports for 30 days.
It has read-only access and does not move confidence tags or deploy anything.
A failed run leaves logs instead of a passing report.

The report includes Git process counts and CPU time by command from the
engine test profiler. Coverage varies by night, so the workflow also runs
seed `202612251002` on main and its first parent (`--git-baseline HEAD^1`).
It compares these runs only when event counts by kind and check counts
match. It flags increases of at least 5% in processes or 10% in CPU for
investigation. These are advisory. See `fixed.log` and `baseline.log` for
costs by caller. Use `soak.log` for the full run.

To run it locally, use Python 3.9 or newer, Go, Git and tar. Run from the
repository root and give each run a new directory. The script runs code from
a temporary archive of the named revision (default HEAD), so use trusted
commits only. Local edits are excluded.

```sh
script/verify run /tmp/candidate --revision confidence/staging
script/verify run /tmp/running --revision env/production
script/verify review /tmp/candidate --baseline /tmp/running
```

Review reads the current production preview with `script/trib promote -json
production`. It checks both revisions before comparing fixed-seed Git costs and
median time per operation. Positive percentages mean higher costs. Use the same
machine and Go version under similar load. Repeat the measurement to
confirm a difference.
Omit `--baseline` to review only the candidate, for example when production
predates the benchmarks. Use `--stage` to review another environment.

Use `--duration 1m --seed 2` for a shorter run. The budget stops new seeds
from starting. Look in `soak.log` for coverage, `bench.log` for raw samples
and `report.json` for the exact revision and completed seeds. Reproduce a
failure on that revision with `go test ./internal/engine -run '^TestSimulation$'
-sim.seed 2`, replacing 2 with the failing seed.
