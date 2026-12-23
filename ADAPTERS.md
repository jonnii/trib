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
| [Forge](#forge) | which pull requests are open, and approved? | shows branches; anyone who can push can land | design |
| [Builds](#builds) | run this check on this commit | runs it on this machine | design |
| [Agent](#agent) | mend this | takes the commit out and leaves the rest to you | design |
| [Deployment](#deployment) | which commit runs there? later: deploy this one | asks a URL, and never deploys | design |

A seam is settled once two real tools use it. Until then, expect it to change.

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
- Ignore fields you don't know. `version` changes if ignoring them would be wrong.
- It has 30 seconds. Work waits to land while trib asks, so be quick. Builds and agents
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

For each branch: its pull request's number, title, address and whether it is a draft, who
approved which commit, and who asked for changes. trib would show them, and let a project
require an approval to land. The adapter says "Ann approved 5db743e8"; whether that still
counts after another push is for trib to decide.

A second question would post a commit's state back. Without a forge, nothing changes.

On GitHub, one request answers this and the question about stacks. They stay separate
because stackit knows stacks and not approvals, but one program could answer both.

## Builds

The question is what `Backend` in `backend.go` asks today: run this command on this commit,
send the output as it arrives, and say whether it passed and how long it took. Not being
able to tell isn't the same as failing.

A build takes minutes, so the rules above need two additions, which [agents](#agent) need too:

- The request says how long the adapter has. It keeps running until there is an answer,
  and follows a Jenkins build or a hosted agent by itself. What it prints to standard error
  is the log.
- If trib no longer wants the answer, it sends SIGTERM. The adapter then stops what it
  started, and exits.

What trib keeps between runs, and running a failed check again from nothing, belong to the
local backend. Another one brings its own.

## Agent

This is about trib asking an agent for something. The other way round needs no adapter: an
agent uses trib [through its commands](README.md#from-an-agent).

When trib has taken out the commit that broke main, someone still has to mend it. That
could be an agent. By then main is healthy, so nothing waits for it.

```json
{"version": 1, "ask": "fix", "target": "main", "seconds": 900,
 "culprit": {"commit": "5db743e8…", "title": "cache the totals", "author": "Ann"},
 "checks": [{"name": "test", "command": "go test ./...", "output": "…"}],
 "prompt": "The commit \"cache the totals\" made test fail on main. Its changes are …"}
```

The working directory is a checkout of main with the culprit's changes put back. `prompt`
says all of it in words, so an adapter can be a few lines that pass it on. The prompt is
trib's, not the agent's or the project's.

```json
{"summary": "Clear the totals when an order changes"}
```

The answer is whatever changed in the checkout. An agent that works elsewhere pushes a
branch, and adds `"commit": "<hash>"`. One that gives up answers `{"gave_up": "why"}`.

**No special rights**

- The agent edits files. trib commits them, under the agent's name, and hands them
  over like anyone's work: same checks, same queue, handed back if they fail.
- trib doesn't believe what the agent says. Only the checks count.
- It never gets the key trib pushes with. It runs as a user of its own, because its key
  shouldn't be in reach of checks, nor trib's key in reach of the agent.
- It gets one try for each culprit, and a time limit. Then it is up to a person, and the
  page says so. trib never asks for a mend of a mend.
- A change to `trib.yaml` is refused. trib can't tell when an agent weakens a test to make
  it pass, though. A team that worries about that should require an approval, through the
  [forge](#forge).
- An agent runs code from the repository, and that code can read the agent's own key.
  Give it a key with a spending limit that opens nothing else.

**Checked against**, from their documentation on 2026-12-23. None of them has been run
with this yet.

| | Runs without a person | What shaped the design |
|---|---|---|
| [Claude Code](https://code.claude.com/docs/en/headless) | `claude -p` | without `--bare`, it also runs hooks that the repository sets up |
| [Codex](https://learn.chatgpt.com/docs/non-interactive-mode.md) | `codex exec --sandbox workspace-write` | can't write to `.git` or use the network, so trib commits and pushes |
| [Gemini CLI](https://geminicli.com/docs/cli/headless/) | `gemini -p` | its exit status says whether it ran, not whether it mended anything |
| [Copilot cloud agent](https://docs.github.com/en/copilot/how-tos/use-copilot-agents/cloud-agent/use-cloud-agent-via-the-api) | a request to GitHub's API, then ask how it is going | has no use for a checkout, so an answer can be a commit |

The first three are the same shape: a prompt goes in, and files change. The fourth is why
an adapter may take its time and answer with a commit.

## Deployment

A stage's `environment` is a seam already: any tool fits if what it deploys can say its own
commit at a URL. So an adapter is only needed for software that can't, where Octopus or
Railway has to be asked instead, and to deploy.

Deploying would be a second question: put this commit there. trib would ask that only for
commits that passed the stage before, and then watch the environment as it does now.

## Where trib assumes a tool today

The program itself assumes only git, with a remote called `origin`. `deploy/` assumes
GitHub, because it is how trib runs for its own repository. It passes no variables on to
adapters and has none installed.
