# Adapters

trib has opinions about how work flows, and none about which tools your team uses.

**The core** isn't swappable: git as the shared record, evidence on commits, the queue,
stages and their tags, and what trib does when main breaks. It works with nothing but
git and shell commands.

**An adapter** connects one of your tools. It is a separate program, in any language,
that gets a question as JSON and answers with facts. trib decides what they mean: a tool
can say that one branch builds on another, but not that something should land.

| Seam | trib asks | Without an adapter | Now |
|---|---|---|---|
| [Stacks](#stacks) | what does each branch build on? | goes by the commits | works, with stackit and GitHub |
| [Forge](#forge) | which pull requests are open, and who approved what? | shows branches; anyone who can push can land | works, with GitHub |
| [Builds](#builds) | run this check on this commit | runs it on this machine | design |
| [Workers](#workers) | have this many machines ready for checks | uses the ones that connect | works, on one machine; Railway tried by hand |
| [Promotion hooks](#promotion-hooks) | does this commit qualify for this environment? | uses stage evidence | works, with your own programs |
| [Deployment](#deployment) | put this commit there | asks a URL what runs, and never deploys | works, with Railway |
| [Merging](#merging) | can you merge these files, which git can't? | hands the work back | works, with Mergiraf |
| [People](#people) | who is this, and what can they do in the repository? | asks for one password | built for GitHub, not tried with real accounts |
| [Manifest](#manifest) | what else should a person know before promoting this? | goes by the commits and their evidence | design |

A seam is settled once two real tools use it. Until then, expect it to change.

To run something of yours when main breaks or work is handed back, use a
[hook](README.md#hooks).

Agents aren't a seam. trib never starts one: they use trib [through its
commands](README.md#from-an-agent), like people do. A hook can start one, if you want that.

## Choosing one

```yaml
adapters:
  stacks: stackit
```

That runs a program called `trib-stacks-stackit`, found on the `PATH` of the machine
that runs `trib watch -land`. Nothing else has to be installed anywhere: that machine
publishes what it learns, and `trib status` and the page read it from the repository.

trib.yaml has a name and not a command on purpose. An adapter may hold a token, and
anyone who can land work can change trib.yaml. Which program gets the token is up to
whoever runs the machine. Put secrets in variables that start with `TRIB_ADAPTER_`:
trib doesn't pass those to checks. Checks that run as the same user could still find
them, so use `-check-user` too.

## The rules for all of them

- One JSON object on standard input, one on standard output, then exit. The working
  directory is a clone of the repository.
- If it can't answer, it prints why on standard error and exits with another status than
  0. trib shows that, goes on with the last answer or without one, and asks again later.
  Only [approvals](#forge) are different: newer work waits, since landing can't be undone.
- Give the list even if it is empty: `{"pulls": []}` says that there are none, and `{}` doesn't
  say anything. trib takes an answer that lacks what it needs, or has a word it doesn't know in
  `says`, `state` or `kind`, as no answer at all.
- Ignore fields you don't know. `version` changes if ignoring them would be wrong, so refuse
  another version, and any `ask` that you can't answer.
- It has 30 seconds. Work waits to land while trib asks, so be quick. Builds
  [will get longer](#builds).

### Trying one

```sh
trib adapter check forge github
```

That runs `trib-forge-github` in this repository the way that `trib watch` does, and says which of
these rules it keeps to. It works for an adapter in any language, and exits with status 1 if one is
broken, or 2 if the adapter can't answer here. Set its variables first. It only asks what changes nothing, so it doesn't try to
deploy or to start workers. It can't tell whether an answer is true either, only whether trib can
rely on its form.

## Stacks

```json
{"version": 1, "ask": "stacks", "remote": "origin", "target": "main",
 "branches": ["user-api", "user-model"]}
```

```json
{"branches": [{"name": "user-api", "on": "user-model"}, {"name": "user-model", "on": "main"}]}
```

Leave out branches the tool doesn't know. trib works those out from the commits.

Commits show a stack only until someone changes the lower branch. Then the upper one
still has the old commits, and would land them. With an adapter, trib knows better:

- Work lands after the branches below it, whatever order it was handed over in.
- Each submitted parent must land before its child, even if the child contains every parent commit.
- The stacks adapter can identify a parent that has no request yet. If
  that isn't handed over, or was handed back, `trib status` and the page say so.
- Once a parent lands, the next branch can proceed. If the worker saw a child
  include a parent that was later rewritten or deleted, the child stays held
  until the original commit lands or the child is restacked and resubmitted.

trib asks when work is handed over, and once a minute. It also asks before it
[deletes branches that landed](README.md#branches-that-landed), and then `branches` has those
too. It keeps the ones that an open pull request comes from or goes into.

### Landing a whole stack

[`trib land --stack`](README.md#landing-a-stack-together) also asks the adapter for stacks, or the
one with the forge's name if `stacks` isn't set. This runs where somebody hands the stack over and
with their access, so install the adapter there. The watcher's token stays read-only.

```json
{"version": 1, "ask": "prepare", "remote": "origin", "target": "main", "branch": "user-api"}
```

```json
{"members": [
  {"branch": "user-model", "commit": "1f0aa9c2…", "into": "main", "number": 11, "url": "https://…"},
  {"branch": "user-api", "commit": "5db743e8…", "into": "user-model", "number": 12, "url": "https://…"}],
 "keep": "stack"}
```

That only says what is in the stack, from the bottom up, and changes nothing. trib checks that the
branches are at these commits, that each has the work of the one below, and that people have
approved them. Then it asks the same with that answer as `plan`, and the adapter gets the pull
requests ready, so that the forge shows them as merged once the top one is on the target. trib may
ask that again after an interruption. If it fails, it leaves things as they were.

A tool that makes one more pull request of the whole stack says `"combines": true`, and once that is
there, has it in `combined`, with the same fields as a member. Then that lands, and it can be
approved in place of the members. trib checks that it is nothing but a clean merge of the top member
into a commit of the target. To go on with one from another machine, trib asks with its `number` in
place of `branch` and `plan`, and the adapter answers with the plan that it was made with, even if it
is closed by then. `notes` are for the person who runs trib, and trib gives `keep` back
as it is.

```json
{"version": 1, "ask": "finish", "remote": "origin", "target": "main", "landed": true, "plan": {…}}
```

```json
{"done": true}
```

If `landed` is false, the stack won't land as it is, and the adapter puts everything back. Both
questions have 5 minutes. An adapter that can't do this refuses them, and its branches land one by one.

**With GitHub:** `trib-stacks-github` uses `TRIB_ADAPTER_GITHUB_TOKEN`, `GH_TOKEN` or `GITHUB_TOKEN`,
or else the sign-in of `gh`, and has to be able to write pull requests. GitHub only marks the lowest
pull request of a stack as merged when a commit is pushed to its base, and doesn't let the bases of
the others change. So the adapter dissolves the stack and has every pull request go into the target.
If the work is handed back, it changes the bases back and makes the stack again.

**With Stackit:** `trib-stacks-stackit` runs `stackit merge`, 0.32 or newer.

This repository uses `stacks: stackit` with `forge: github`. Stackit supplies
published parent relationships. GitHub supplies reviews and pull request bases
for approval checks. Creating branches locally with Stackit and handing them
over with `trib land` alone leaves the metadata local. For those branches,
submit parents first so the worker can use Git ancestry. Use `stackit submit`
when you also want to publish the stack for review.

| | `stackit` | `github` |
|---|---|---|
| Install | `go install github.com/jonnii/trib/adapters/trib-stacks-stackit@latest` | the same, with `trib-stacks-github` |
| Reads | what `stackit submit` pushed to `refs/stackit/metadata/` | the base of each open pull request |
| Needs | only git | `TRIB_ADAPTER_GITHUB_TOKEN`, which can read pull requests |
| Covers | stacks made with stackit, trees included | GitHub's stacks, and pull requests chained by hand |
| Landing it whole | with one more pull request | with the pull requests themselves |

stackit can create GitHub's stacks too. Then either adapter will do, and `stackit` needs
no token. `github` can do without one for a public repository, but GitHub allows 60
requests an hour that way, which is too few for a busy queue.

To exercise progressive landing and restacking with the Stackit CLI installed,
run this from the repository root. It uses a temporary local remote and skips
if `stackit` is missing from `PATH`.

```sh
go test ./internal/engine -run '^TestStackitProgressiveLanding$' -count=1 -v
```

## Forge

```json
{"version": 1, "ask": "pulls", "remote": "origin", "target": "main",
 "branches": ["add-report", "user-api"]}
```

```json
{"pulls": [{"branch": "add-report", "into": "main", "number": 12, "title": "Add a report",
  "url": "https://github.com/o/r/pull/12", "draft": false, "head": "5db743e8…",
  "reviews": [{"by": "ann", "says": "approved", "commit": "5db743e8…"}]}]}
```

That runs `trib-forge-github` for `adapters: {forge: github}`. Give at most one open pull
request for each branch: the one into the target, or else the newest.

`reviews` has the last word of each person who may change the repository: `approved` or
`changes`, and the full hash of the commit they looked at. If the forge doesn't know that, give
the `time` they said it instead of the `commit`. Leave out comments, programs, and
people who can only read. Whether an approval still counts after another push is for trib
to decide, and so is [whether the work needs one](README.md#asking-for-a-persons-approval).

`closed` can have the newest pull request of branches without an open one, with its last commit
as `head`, when it `ended`, and `"merged": true` if it was. trib then stops showing the branch
as work in progress until there is a new commit on it, and doesn't land work with that `head`
unless it was merged.

trib asks when work is handed over, and once a minute. It also asks before it
[deletes branches that landed](README.md#branches-that-landed), and then `branches` has those
too. It keeps the ones that an open pull request comes from or goes into. For a Stackit consolidation, return the full current commit in `head` for every PR.
Only reviews with an exact `commit` count for that request. The pull requests also say what
builds on what, so on GitHub this makes the adapter for stacks unnecessary. If you name one
anyway, that one counts. `"stacked": true` on a pull request says that the forge has it in a stack
and won't let its base change on its own.

An adapter can also read what the forge sends when something changes. Whatever arrives at the
page's `/hooks/forge` goes to the adapter on the machine that runs `trib serve`:

```json
{"version": 1, "ask": "news", "headers": {"x-github-event": "push", "x-hub-signature-256": "sha256=…"},
 "body": "eyJyZWYiOiAicmVmcy9oZWFkcy9hZGQtcmVwb3J0In0="}
```

```json
{"news": [{"kind": "pushed", "branch": "add-report"}]}
```

`body` is in base64, so that the adapter can check the signature. **It has to**, because anyone
can send something there. If it isn't from the forge, answer `{"refused": true}`. The other
kind is `pull-changed`, for pull requests and what people say about them. Leave out `branch` if
the forge doesn't say it, and give an empty list for anything else. trib only takes this as a
reason to look sooner. An adapter that can't do it answers with an error, and trib goes on
looking by itself.

**With GitHub:**

- Install it with `go install github.com/jonnii/trib/adapters/trib-forge-github@latest`.
- It goes by the address of the remote, so it also asks a [GitHub Enterprise](README.md#github-enterprise).
- To hear from GitHub at once, [add a webhook](https://jonnii.github.io/trib/monitoring/#watching-from-a-server).
- It needs `TRIB_ADAPTER_GITHUB_TOKEN`: a fine-grained token for the repository, with
  read-only access to pull requests. It never writes.
- It makes one request for every 100 open pull requests, one for those closed last, two for each branch's reviews
  and comments, and one for each person who approved. GitHub allows 5,000 an hour, which is
  enough for about 35 branches with a pull request.
- Pull requests from forks aren't shown, because trib only lands branches of the repository.
- **Approving.** Press "Approve", or write `approve`, `approved` or `/approve` and nothing else,
  in a review or an ordinary comment. After `/approve` there can be more text. GitHub doesn't
  let you press the button on your own pull requests, which include those that your agents
  open with your account. An agent with your account can write it too, so give agents an
  account of their own if you want to rule that out.
- A comment doesn't say which commit it is about. It counts for what trib had seen on the
  branch by then, and only until that changes. If you comment within seconds of a push, trib
  may ask for another approval.
- When trib lands the work, GitHub shows the pull request as merged. That only goes for its
  base branch, and GitHub refuses to change the base afterwards. So trib holds a stacked pull
  request until its base is the branch that the work lands on. GitHub changes that
  by itself if you delete the branch below after it was merged.
- A rule on GitHub that main needs a pull request also stops trib, unless its key may bypass
  the rule. "Dismiss stale approvals" undoes an approval when the work is handed over after
  it, because that adds a commit. Leave it off, since trib checks that itself.

**Not there yet:** posting a commit's state back, which would take a token that can write.

## Builds

The question is what `Backend` in `backend.go` asks today: run this command on this commit,
send the output as it arrives, and say whether it passed and how long it took. Not being
able to tell isn't the same as failing.

A build takes minutes, so the rules above need two additions:

- The request says how long the adapter has. It keeps running until there is an answer,
  and follows a Jenkins build by itself. What it prints to standard error
  is the log.
- If trib no longer wants the answer, it sends SIGTERM. The adapter then stops what it
  started, and exits.

Machines that run `trib work` need no adapter, see [Running checks on other
machines](README.md#running-checks-on-other-machines). This is for a build system that a team
already has.

What trib keeps between runs, and running a failed check again from nothing, belong to the
local backend. Another one brings its own.

## Workers

[Workers](README.md#running-checks-on-other-machines) connect to `trib watch` by themselves, so it
needn't know where they are. How many there should be depends on the work, and `trib
watch -scale 1-4 -scale-with local` asks `trib-workers-local` for that many. This is set where
`trib watch` runs and not in `trib.yaml`, because it costs money.

```json
{"version": 1, "ask": "workers", "want": 3}
```

```json
{"have": 2, "why": "the third is still being built"}
```

trib asks when the number changes, and the same again every minute, so that a worker that died is
replaced. Start and stop only what it takes to get there, and answer right away. trib counts on a
worker once that connects, not once the adapter says so. The adapter gets `TRIB_WORK_PASSWORD`,
which the workers need.

By default trib asks for fewer workers only after 5 idle minutes. An adapter that lets running
checks finish when it shrinks the pool can include `"can_drain": true` in its answers. Then trib
can also [ask for fewer while checks run](README.md#running-checks-on-other-machines).
Send SIGTERM once so the departing workers stop taking new work and finish what they have.

**On one machine:** `go install github.com/jonnii/trib/adapters/trib-workers-local@latest`, and
set `TRIB_ADAPTER_LOCAL_WORKER` to the command for one worker. It runs each in the background in a
repository of its own, under `trib-workers` in the `.git` directory of the watcher's clone, with
its log next to that. They go on when `trib watch` stops, and wait for the next one.

**With Railway:** `trib-workers-railway` changes the number of replicas of the service that runs
`trib work`, named in `TRIB_ADAPTER_RAILWAY_WORKER`. It uses the same `TRIB_ADAPTER_RAILWAY_TOKEN` as
[deployment](#deployment). The service has to run in one region, and Railway keeps at least one
replica. Railway starts the last deployment again with the new number, so it is the same commit, but
the workers are all new ones. Set the draining time under Settings, Deploy to at least the length
of the slowest check. At 600 seconds or more the adapter reports `can_drain`. Checks that outlast
the draining time may have to run again.

If you write one yourself: don't commit the number as a change to the environment, as `railway
scale` does. For a service pinned to a commit, Railway then deployed the newest one of its branch.

## Merging

Git finds a conflict wherever both sides changed the same lines, even if the changes have nothing
to do with each other. A tool that knows the language can settle some of those.

```yaml
adapters:
  merge: mergiraf
```

```json
{"version": 1, "ask": "merge", "files": [
  {"path": "api/user.go", "base": "…", "ours": "…", "theirs": "…"}]}
```

```json
{"files": [{"path": "api/user.go", "merged": "…"}]}
```

`ours` is what the target has, and `theirs` comes from the work that is to land. Leave out the files
that you can't merge for certain. If any is left out, the work is handed back as before.

trib only asks if git can't merge some work, and then remembers the answer for those versions. The
work still has to pass its checks with the merged files, and the commit that lands it names them after
`Trib-Settled`. trib doesn't ask about, or doesn't take the answer for:

- files that one side deleted, renamed or added, and those that aren't text or are over 1 MB
- `trib.yaml`, and what [takes a person's approval](README.md#asking-for-a-persons-approval)
- files that no check sees before the work lands
- hotfixes, which go on top of what an environment runs

If the tool fails, the work is handed back with the reason, and trib doesn't ask again for a minute.

The tool runs on a [worker](README.md#running-checks-on-other-machines) if there are any, like the
rest of what a project needs, and otherwise where `trib watch -land` runs. Workers look for it on their
`PATH` when they start. It takes no room from checks there, so a busy worker answers too. If no worker
has it, or none is connected within 30 seconds, the work is handed back. trib doesn't start a worker for this.
`trib conflicts` doesn't know about the tool, so it also shows conflicts that this would settle.

**With [Mergiraf](https://mergiraf.org):** put `mergiraf` and `trib-merge-mergiraf` on the `PATH` of
your workers, or of the machine that runs `trib watch -land` if you have none. The `trib-worker` image
has only the second. To get the other one, build
[your own image](README.md#for-your-own-project) from it, or run `cargo install --locked mergiraf`. Then
`trib adapter check merge mergiraf` says whether it works there. `go install github.com/jonnii/trib/adapters/trib-merge-mergiraf@latest`
gets the adapter if you don't use the image.

## Promotion hooks

For each name under a stage's [promotion settings](README.md#release-candidates-by-environment),
the watcher runs `trib-hook-<name>` with one JSON question on standard input. If one of
the steps in `trib.yaml` has that name, it
[asks that](https://jonnii.github.io/trib/releasing/#ask-somebody-first) instead.
It runs in the watcher's repository with the same environment as an adapter,
including `TRIB_ADAPTER_*` variables. Use the supplied hashes to identify the change.
The checked-out files may be for another commit.

```json
{"version":1,"event":"promotion","repo":"shop","branch":"main","stage":"production",
 "from":"1f0aa9c2…","commit":"5db743e8…","config":"abe52ce9…"}
```

`repo` is the directory name. `stage` names the destination. `from` is what runs
there (empty if unknown), `commit` the target, and `config` the Git blob ID of
the branch's current `trib.yaml`. IDs are full length. Key a manual approval by
the repository, branch, destination, both versions and config. Make repeated calls
safe, including after a watcher restart.

Exit successfully within 30 seconds and print one answer on standard output.
A bare JSON `true` or `false` also works for a decision without a reason.

| Example answer | State | Effect when required |
|---|---|---|
| `{"passed":true,"reason":"QA approved"}` | passed | Satisfies this requirement |
| `{"passed":false,"reason":"Regression in backtest"}` | failed | Blocks deployment |
| `{"pending":true,"reason":"Awaiting QA"}` | pending | Blocks while awaiting a decision |
| Timeout, nonzero exit, empty or invalid output | unanswered | Blocks until the service answers |

An advisory hook never blocks. Keep secrets out of `reason`, which goes into Git
and the preview. The watcher runs up to four promotion hooks concurrently. It
shows `checking` before the first answer and retries pending and unanswered hooks
after at least 30 seconds. A yes or no is final for that review. The watcher keeps
up to 50 recent reviews per destination for the current running version and
config. Advancing the branch alone leaves decisions intact.

The watcher starts with the newest preceding pass and eligible hotfixes. For
a previously unreviewed older version, an explicit deployment request starts
the review. The watcher checks every required answer again in the stored review
before it starts deployment. If a request is refused, ask again once the checks
pass. An approval alone never starts a deployment.

## Deployment

What runs somewhere needs no adapter: a stage's `environment` is a URL that answers with the
commit. To also put commits there with [`trib promote`](README.md#promoting), name an adapter
in the stage. `deploy: railway` runs `trib-deploy-railway`. To run a script of your own, you need
no adapter, but [a step](doc/src/release-script.md).

```json
{"version": 1, "ask": "deploy", "stage": "production", "commit": "5db743e8…",
 "since": "2026-12-23T21:30:00Z"}
```

```json
{"state": "deploying", "why": "page is building", "url": "https://railway.com/project/…"}
```

`state` is `deploying`, `deployed` or `failed`. trib asks the same again every few seconds, so
the answer has to come right away and asking must do no harm: start the deployment only if it
isn't there or under way. The next question may come from another process, because trib can be
what is being deployed. `since` is when trib took the request on. A deployment of that commit
that failed before then doesn't count. A `why` with `deployed` is for what went wrong without
keeping the commit from running; people see it next to the promotion.

trib decides what may be deployed, and only asks for commits that passed the stage before. It
believes `deployed` once the environment's URL says the same. It gives up after 30 minutes,
or after 5 if the adapter only fails.

An adapter can also answer what runs there, which trib asks every two minutes. If a service
runs something else than the last promotion put there, `trib status` says so. trib doesn't change it.
An adapter that can't tell exits with an error, as for any question it doesn't know.

```json
{"version": 1, "ask": "running", "stage": "production"}
```

```json
{"services": [{"name": "page", "commit": "5db743e8…"}, {"name": "watcher", "commit": "1f0aa9c2…"}]}
```

**With Railway:**

- Install it with `go install github.com/jonnii/trib/adapters/trib-deploy-railway@latest`.
- It needs `TRIB_ADAPTER_RAILWAY_TOKEN`: a project token, which works for one environment. That
  has to have the name of the stage. The token can do more there than deploy, such as change
  variables, because Railway has none that can do less.
- `TRIB_ADAPTER_RAILWAY_SERVICES` has the services to deploy, such as `page,watcher`. Each has to
  run the commit before the next one starts, and if one fails the rest stay as they are. If
  `trib watch` is one of them, put it last.
- The services have to be connected to the repository, and shouldn't deploy new commits by
  themselves.
- Where Railway has a commit saved for a service, it goes back to that one when somebody changes
  a setting. So once everything runs, the adapter saves the promoted commit there. It doesn't if
  other changes are staged in Railway, because it would apply those too.
- trib's own production is deployed this way. Its page and its `trib watch` took under two
  minutes together, and `trib watch` went on with the promotion after it was replaced itself.

## Connections

`trib host -connect github` lets a person connect an account on the page, so that trib gets into its
repositories without keys made by hand. It runs `trib-connect-github`, which answers five questions.
It is only for `trib host`, so it isn't in `trib.yaml`. What the adapter needs to remember goes into
`kept`, which can be anything. trib stores it and hands it back, and shows it to nobody.

| `ask` | Asks for | Answer |
|---|---|---|
| `connect` | where to send the person, who comes back to `back` with `state` | `tool`, `action`, `fields`: a form that the browser posts |
| `connected` | what to remember, given the `query` that they came back with | `name`, `manage`, `kept` |
| `repositories` | what the connection reaches | `repositories`, each with `name` and `url` |
| `access` | a login for the repository at `url` | `user`, `password`, `ends`, and optionally `password_file` and `env` |
| `which` | which repository something sent to `hook` is about | `url`, or `refused` if the tool didn't send it |

trib asks for `access` again before the login `ends`, and keeps the password in a file that git reads
each time. `password_file` names a variable that tells the project's other adapters where that file
is, and `env` has more variables for them. All begin with `TRIB_ADAPTER_`. What the tool sends goes on
to the project's page, whose forge adapter looks at the signature again.

`adapter/connect.go` has the fields, and `adapter.Connector` answers them in Go.

## People

`trib serve -people github` lets people sign in to the page with their account on GitHub. It runs
`trib-people-github`, which answers three questions. The name isn't in `trib.yaml`, because whoever
changes that could then let others in.

| `ask` | Asks for | Answer |
|---|---|---|
| `sign-in` | where to send someone, who comes back to `back` with `state` | `tool`, its name, and `url` |
| `signed-in` | who that is, given the `query` that they came back with | `id`, which never changes, and `name` |
| `person` | what the account with that `id` and `name` can do in the repository of `remote` | `can`, which is `nothing`, `read` or `push`, and `public`, which says whether anyone can read it |

`challenge` and `verifier` are for [PKCE](https://datatracker.ietf.org/doc/html/rfc7636), with
SHA-256. trib checks `state`. It also asks `sign-in` when it starts, and doesn't start if the adapter
can't answer, so say there what setting is missing. If the name belongs to an account with another
`id` now, that person can do `nothing`. Don't keep what someone's sign-in gives access to.

What somebody can do on the page is up to trib: `push` lets them promote, and `read` lets them look
unless the repository is public. `adapter/people.go` has the fields, and `adapter.People` answers
them in Go. The [README](README.md#signing-in-with-github) says how to set it up for GitHub.

## Manifest

What a person sees before they promote something is a manifest. `trib promote -json production`
prints it: the commits it goes from and to, each `change` with who `made` it, its `files` and
its `proof`, what is worth a `look`, and how much differs in the end. trib makes it from git and
the evidence alone.

An adapter would get that on its standard input and answer with more: the tickets or goals
behind each change, a release note, or another reason to look. It would add to the manifest and
not take anything away, since what isn't proven has to show whatever a tool thinks of it. It
would run where the page or the command runs, because a person waits for the answer.

## Where trib assumes a tool today

The program itself assumes only git, with a remote called `origin`. `deploy/` assumes
GitHub and Railway, because it is how trib runs for its own repository. It has the adapters
for the forge and for deploying, and passes only their settings on.

`trib init` drafts checks from GitHub Actions, the only CI it can read. That is in `adapters/ci` and
part of the program, so that a new project needs only one install. For another CI, add a function
like it there and name it in `ci.go`.
