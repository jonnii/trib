# Release with your own script

If you can release from a terminal, TRIB can do it when somebody promotes a commit. You name the
script as a **step**, and TRIB runs it on a [worker](setup.md) and says how it went.

In this example, a shop makes a package, pushes it to an artifact store and has a deployment server
such as Octopus Deploy roll it out. The addresses are made up, so replace those calls with yours.

## 1. Write the scripts

One makes the package, and leaves its version and digest for the other one in the file `$TRIB_GIVES`:

```sh title="ops/package"
#!/bin/sh
set -eu
version=2026.12.$(echo "$TRIB_COMMIT" | cut -c1-8)
work=$(mktemp -d) && trap 'rm -rf "$work"' EXIT
# An earlier try may have got this far.
if ! curl -fsS -o "$work/package" "$SHOP/store/shop-$version.tgz" 2>/dev/null; then
  tar cz src >"$work/package"
  curl -fsS -o /dev/null -T "$work/package" -H "x-key: $STORE_KEY" "$SHOP/store/shop-$version.tgz"
fi
echo "version=$version" >>"$TRIB_GIVES"
echo "digest=$(sha256sum "$work/package" | cut -d' ' -f1)" >>"$TRIB_GIVES"
```

The other one deploys that package, and ends well once that is done. The last lines it prints say
why if it fails.

```sh title="ops/release"
#!/bin/sh
set -eu
if ! curl -fsS -o /dev/null "$SHOP/releases/$package_version" 2>/dev/null; then
  curl -fsS -o /dev/null -H "x-key: $OCTOPUS_KEY" "$SHOP/releases" -d "{\"version\":\"$package_version\",
    \"package\":\"shop-$package_version.tgz\",\"digest\":\"$package_digest\",\"commit\":\"$TRIB_COMMIT\"}"
fi
id=$(curl -fsS -H "x-key: $OCTOPUS_KEY" "$SHOP/deployments" \
  -d "{\"version\":\"$package_version\",\"env\":\"$TRIB_STAGE\"}")
echo "deployment $id of $package_version is running"
until [ "$(curl -fsS "$SHOP/deployments/$id")" = done ]; do sleep 1; done
```

- A step starts in a fresh checkout of the commit, with these variables: `TRIB_COMMIT`, `TRIB_STAGE`,
  `TRIB_FROM` for the commit that ran there before, and `TRIB_PROMOTION`, which is different each
  time somebody promotes.
- **A release has to be safe to run again.** TRIB never repeats a step by itself, but promoting a
  commit a second time, or going back to it, does. So the script looks for each thing before it
  makes it.
- It should fail if the deployment does. This made-up server only has `done`. For a real one, also
  look for its other results.

## 2. Name it in trib.yaml

```yaml
steps:
  package:
    run: ops/package
    gives: [version, digest]
    with: {SHOP: "https://deploy.example.com"}
    secrets: [STORE_KEY]
  release:
    run: ops/release
    needs: [package]
    with: {SHOP: "https://deploy.example.com"}
    secrets: [OCTOPUS_KEY]

stages:
  - name: fast
    checks: [test]
  - name: production
    environment: https://www.example.com/version
    deploy: release
    checks: [production-up]
```

`environment` has to answer with the full hash of the commit that runs there. TRIB only calls the
release done once it does.

`release` needs `package`, so TRIB runs that first. **A step that others need runs once.** TRIB keeps
what it gave for the same command and files, so production gets the very package that staging had, and
so does a version that you go back to. That is why such a step doesn't hear which stage it is for.

## 3. Give a worker the keys

A step lists the names of its secrets, and the values stay on the machine that runs it. There, each
one has `TRIB_SECRET_` in front:

```sh
export TRIB_SECRET_STORE_KEY=... TRIB_SECRET_OCTOPUS_KEY=...
trib work -for http://trib.example.com:7338 -take release=1
```

Only a worker that has all of a step's secrets gets the step, and nothing but the step gets them.
With `-take release=1` a worker only runs steps, so code that agents are still working on never runs
on the machine with your keys. TRIB takes the secrets out of what a step prints, but only as they
are. It can't recognize one that was encoded or cut in two.

Without workers, steps run where `trib watch` does, as checks do, and it needs the variables.

Then promote:

```
$ trib promote -from d5f8ce69 production 5db743e8
asked for 5db743e8 on production
deploying 5db743e8, asked by Ann: release is running
production runs 5db743e8, and it passed there
```

`trib releases production` then says which package went out, and so does the dashboard.

## Hand something on

A step lists what it gives in `gives`, and writes a line with `name=value` for each to `$TRIB_GIVES`.
The steps after it get each one as a variable with the name of the step in front, such as
`$package_digest`. For a step called `web-app` it is `$web_app_digest`.

- Without all that it lists, the step has failed.
- Everybody who can read the repository can see these values, so TRIB refuses one that has a secret of
  the step in it. Keep large things in your store, and hand on where they are.
- `url` is special: it becomes the link to follow the deployment.
- Each commit that changes anything has its own package. With `files`, commits that change none of
  those share one. `environment` still has to answer with the commit that you promoted, so don't
  build the commit into a package that several share.

## Several steps

`deploy` can be a list. TRIB runs one after the other and stops at the first that fails. Names that
aren't steps are [adapters](adapters.md#deployment):

```yaml
    deploy: [migrate, railway, tell-support]
```

What deploys a commit is what its own `trib.yaml` says, so production gets it the same way as
staging did. That also goes for an older commit that you go back to.

## Wait for something

A step that can't go on yet exits with status 75. TRIB runs it again after 15 seconds, and later up
to every 5 minutes, until it ends in another way. That suits an app store's review or a rollout that
takes hours. It holds no worker meanwhile, and goes on if `trib watch` restarts.

```sh title="ops/wait-for-review"
#!/bin/sh
case $(curl -fsS "$STORE/review/$TRIB_COMMIT") in
  approved) ;;
  rejected) echo "the store said no"; exit 1 ;;
  *) echo "in review"; exit 75 ;;
esac
```

A step has 30 minutes, with all of its tries. Set `limit` for more, such as `limit: 72h`.

## Keep the script away from the repository

Whoever can land a change to `ops/release` can use its keys at the next release. If that is too
much, let such changes [wait for an approval](landing.md), or install the script yourself and name it
with `use`:

```yaml
steps:
  release: {use: shop, with: {region: eu}, secrets: [OCTOPUS_KEY]}
```

That runs a program called `trib-step-shop` on the machine that runs `trib watch`, which needs its
secrets there. With `on: worker` it runs on a worker instead. Its parameters, and what other steps
gave, have `TRIB_WITH_` in front, such as `TRIB_WITH_region`. A script from the repository can't run
on the server, because that can push and has every token.

## Everything a step can have

| | |
|---|---|
| `run` | A command from the repository. A step that has only this can be written as `release: ops/release` |
| `mise` | [Tasks of mise](checks.md) instead |
| `use` | Or an installed program, `trib-step-<name>` |
| `on` | `worker` or `server`. Only `use` can have `server`, and has it if you don't say |
| `with` | Parameters, which are variables for the step |
| `secrets` | Names of what only this step gets |
| `gives` | Names of the values that it leaves for others |
| `needs` | Steps that have to be done before it, once for all stages |
| `files` | Patterns for the only files it sees. Without them it sees all |
| `limit` | How long it can take in all, 30 minutes if you don't say |

## If something goes wrong

| What you see | What it means |
|---|---|
| `release: it failed: …` | It ended with those lines. The end of its output is in the log of `trib watch` |
| `release waits, because no worker takes release and has OCTOPUS_KEY` | Start a worker that has it, or look for a typo in the name |
| `nobody can tell how it ended` or `trib watch was replaced while release ran` | It was cut off, and could have done its work. See what your deployment tool says before you promote again |
| `it ended well, but left no digest in $TRIB_GIVES` | It didn't write all that `gives` lists |
| `waits for package, which runs for staging` | Both need the same package, so it is made only once |
| `waits until release has ended, which still runs for …` | Somebody promoted something else meanwhile. TRIB lets the running step end first, and skips the ones after it |
| `everything ran, but the environment says that it runs …` | The app still answers with another commit. TRIB keeps asking until 30 minutes are over |
| `this version of trib doesn't know the setting "steps"` | Update `trib watch` and the workers first |
