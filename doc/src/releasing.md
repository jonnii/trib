# How releases work

TRIB decides which commit may go where, and keeps a record of what went out. Getting it there is
up to the tools you already have. This page shows what fits and what doesn't yet.

## What happens in a release

1. **A commit qualifies.** It has landed and passed the [stage](stages.md) before the
   destination. You can add [an approval or a check by another tool](#ask-somebody-first).
2. **A person or a script asks for it,** with `trib promote production` or on the dashboard. Both
   show what would change first.
3. **Something deploys it.** That is [a script of yours](release-script.md),
   [an adapter](adapters.md#deployment), or several of them in a row.
4. **The app says what it runs.** TRIB asks the address in the stage's `environment`, and only
   calls the release done once that answers with the new commit.
5. **Checks run there,** and the commit passes the stage. `trib releases production` lists what
   went out, when and who asked.

To go back, promote an older commit that passed. An urgent fix can go
[on top of what production runs](stages.md#hotfixes).

## Find your setup

| Your release process | What to use |
|---|---|
| The platform deploys whatever lands on main | Only `environment` and checks. TRIB follows along |
| Railway | [The adapter for it](adapters.md#deployment), with `deploy: railway` |
| Octopus Deploy, Kubernetes, a cloud's command line or a mix | [A script of your own](release-script.md) |
| Make a package, push it to a store, then deploy it | [Two scripts](release-script.md): one makes the package once, the other deploys it to each stage |
| Somebody has to approve it, or a change board does | [A promotion hook](#ask-somebody-first) |
| Another service checks each version, such as a security scan | [A promotion hook](#ask-somebody-first), which can also be advisory |
| Several test environments in a row | One [stage](stages.md) for each, in order |
| Several regions, one after the other | One stage for each region, or [one step](release-script.md#several-steps) for each |
| Something before or after, such as a migration or a cache to clear | [Another step](release-script.md#several-steps) |
| An app store's review, or a rollout that takes hours | [A step that waits](release-script.md#wait-for-something) |
| Tell people about failures | [A hook](hooks.md) for `broken` or `handed-back`. For a finished release, add a step |

This is all in `trib.yaml`:

```yaml
steps:
  migrate: {run: ops/migrate, secrets: [DATABASE_URL]}
  release: {run: ops/release, secrets: [OCTOPUS_KEY]}

stages:
  - name: fast
    checks: [test]
  - name: staging
    environment: https://staging.example.com/version
    deploy: [migrate, release]
    checks: [staging-up]
  - name: production
    environment: https://www.example.com/version
    deploy: [migrate, release]
    checks: [production-up]
    promotion:
      required: [change-board]
```

## Ask somebody first

A promotion hook is a program called `trib-hook-<name>`, which you install where `trib watch` runs. TRIB gives it the commit and the
destination as JSON, and it answers yes, no or not yet. This one asks a made-up change board:

```sh title="trib-hook-change-board"
#!/bin/sh
set -eu
commit=$(jq -r .commit)
case $(curl -fsS "$TRIB_ADAPTER_CHANGES_URL/ticket/$commit") in
  approved) echo '{"passed": true, "reason": "The change board approved it"}' ;;
  rejected) echo '{"passed": false, "reason": "The change board said no"}' ;;
  *) echo '{"pending": true, "reason": "Waiting for the change board"}' ;;
esac
```

While it says not yet, TRIB asks again about every 30 seconds and refuses to deploy the commit.
A yes only makes the commit ready: somebody still has to promote it. Going back asks the hook
too. [Promotion hooks](adapters.md#promotion-hooks) has everything it gets and can answer.

## What TRIB doesn't do yet

- **It promotes commits, not packages.** [A step](release-script.md#hand-something-on) can say which
  package belongs to a commit. TRIB then keeps that with the release, but you can't promote a package
  that no commit has.
- **Your app needs an address that says what it runs.** Without one, such as for a mobile app or a
  library, TRIB can't tell that a release is done.
- **It deploys only when somebody asks,** staging included. If staging should have everything that
  lands, let your platform deploy main there.
- **An adapter has 30 minutes.** After that TRIB calls the deployment failed, even if it is still
  going on. Only a step can [have more](release-script.md#wait-for-something).
- **Adapters and hooks run where `trib watch` runs,** and each can read the secrets of the others.
  Only steps run on [workers](setup.md) and have secrets of their own.
- **Stages are one line for the whole repository.** Two apps in one repository can't have releases
  of their own.
