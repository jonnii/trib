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
| [Deployment](#deployment) | which commit runs there? later: deploy this one | asks a URL, and never deploys | design |

A seam is settled once two real tools use it. Until then, expect it to change.

To run something of yours when main breaks or work is handed back, use a
[hook](README.md#running-something-of-yours).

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
- Ignore fields you don't know. `version` changes if ignoring them would be wrong.
- It has 30 seconds. Work waits to land while trib asks, so be quick. Builds
  [will get longer](#builds).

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
- Work that has everything from the branches below it takes them along, as in git.
- Work that lacks something from a branch below it is held until that has landed. If
  that isn't handed over, or was handed back, `trib status` and the page say so.
- A branch that landed or was deleted holds nothing up.

trib asks when work is handed over, and once a minute.

| | `stackit` | `github` |
|---|---|---|
| Install | `go install github.com/jonnii/trib/adapters/trib-stacks-stackit@latest` | the same, with `trib-stacks-github` |
| Reads | what `stackit submit` pushed to `refs/stackit/metadata/` | the base of each open pull request |
| Needs | only git | `TRIB_ADAPTER_GITHUB_TOKEN`, which can read pull requests |
| Covers | stacks made with stackit, trees included | GitHub's stacks, and pull requests chained by hand |

stackit can create GitHub's stacks too. Then either adapter will do, and `stackit` needs
no token. `github` can do without one for a public repository, but GitHub allows 60
requests an hour that way, which is too few for a busy queue.

## Forge

```json
{"version": 1, "ask": "pulls", "remote": "origin", "target": "main",
 "branches": ["add-report", "user-api"]}
```

```json
{"pulls": [{"branch": "add-report", "into": "main", "number": 12, "title": "Add a report",
  "url": "https://github.com/o/r/pull/12", "draft": false,
  "reviews": [{"by": "ann", "says": "approved", "commit": "5db743e8…"}]}]}
```

That runs `trib-forge-github` for `adapters: {forge: github}`. Give at most one open pull
request for each branch: the one into the target, or else the newest.

`reviews` has the last word of each person who may change the repository: `approved` or
`changes`, and the full hash of the commit they looked at. Leave out comments, programs, and
people who can only read. Whether an approval still counts after another push is for trib
to decide, and so is [whether the work needs one](README.md#asking-for-a-persons-approval).

trib asks when work is handed over, and once a minute. The pull requests also say what
builds on what, so on GitHub this makes the adapter for stacks unnecessary. If you name one
anyway, that one counts.

**With GitHub:**

- Install it with `go install github.com/jonnii/trib/adapters/trib-forge-github@latest`.
- It needs `TRIB_ADAPTER_GITHUB_TOKEN`: a fine-grained token for the repository, with
  read-only access to pull requests. It never writes.
- It makes one request for every 100 open pull requests, one for each branch's reviews, and
  one for each person in them. GitHub allows 5,000 an hour, which is enough for about 70
  branches with a pull request.
- Pull requests from forks aren't shown, because trib only lands branches of the repository.
- **Your own pull requests.** GitHub doesn't let you approve those, and that includes the ones
  your agents open with your account. Instead, choose "Review changes", then "Comment", and
  start the text with `/approve`. It counts for the commit you looked at. An agent with your
  account can do the same, so give agents an account of their own if you want to rule that out.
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

What trib keeps between runs, and running a failed check again from nothing, belong to the
local backend. Another one brings its own.

## Deployment

A stage's `environment` is a seam already: any tool fits if what it deploys can say its own
commit at a URL. So an adapter is only needed for software that can't, where Octopus or
Railway has to be asked instead, and to deploy.

Deploying would be a second question: put this commit there. trib would ask that only for
commits that passed the stage before, and then watch the environment as it does now.

## Where trib assumes a tool today

The program itself assumes only git, with a remote called `origin`. `deploy/` assumes
GitHub, because it is how trib runs for its own repository. It has the adapter for the forge,
and passes only that one's token on.
