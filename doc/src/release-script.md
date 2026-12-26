# Release with your own script

If you can release from a terminal, TRIB can do it when somebody promotes a commit. You need your
script, and a small adapter that runs it.

In this example, a shop makes a package, pushes it to an artifact store and has a deployment server
such as Octopus Deploy roll it out. The addresses are made up, so replace those calls with yours.

## 1. Write the script

It gets the stage and the commit, and ends well once the release is done. The last line it prints
shows in `trib status` and on the dashboard while it runs, and says why if it fails.

```sh title="release-shop"
#!/bin/sh
set -eu
stage=$1 commit=$2
work=$(mktemp -d) && trap 'rm -rf "$work"' EXIT
version=2026.12.$(echo "$commit" | cut -c1-8)
package=shop-$version.tgz

# Make the package once, so that production gets the one that staging had.
if ! curl -fsS -o "$work/$package" "$SHOP/store/$package" 2>/dev/null; then
  echo "packaging $version"
  git archive "$commit" | gzip >"$work/$package"
  curl -fsS -o /dev/null -T "$work/$package" -H "x-key: $TRIB_ADAPTER_STORE_KEY" "$SHOP/store/$package"
fi

# An earlier try may have got this far.
if ! curl -fsS -o /dev/null "$SHOP/releases/$version" 2>/dev/null; then
  digest=$(sha256sum "$work/$package" | cut -d' ' -f1)
  curl -fsS -o /dev/null -H "x-key: $TRIB_ADAPTER_OCTOPUS_KEY" "$SHOP/releases" \
    -d "{\"version\":\"$version\",\"package\":\"$package\",\"digest\":\"$digest\",\"commit\":\"$commit\"}"
fi

id=$(curl -fsS -H "x-key: $TRIB_ADAPTER_OCTOPUS_KEY" "$SHOP/deployments" \
  -d "{\"version\":\"$version\",\"env\":\"$stage\"}")
echo "deployment $id of $version is running"
until [ "$(curl -fsS "$SHOP/deployments/$id")" = done ]; do sleep 1; done
```

- **It has to be safe to run again.** Promoting a commit a second time, or going back to it, runs
  the script again. So it looks for each thing before it makes it.
- It starts in TRIB's own clone, where the files can be of another commit. Use `git archive` or
  `git worktree` to get those of the commit, as above.
- It should fail if the deployment does. This made-up server only has `done`. For a real one, also
  look for its other results.

## 2. Install the adapter

TRIB asks an adapter every few seconds how a deployment is going, and wants the answer at once. This
one starts your script in the background and says how it is doing. It needs `jq` and `setsid`.

```sh title="trib-deploy-script"
#!/bin/sh
# Lets trib promote with a script of yours. It starts the script once for each promotion, in the
# background, and says how that goes each time trib asks.
set -eu
request=$(cat)
field() { printf '%s' "$request" | jq -er ".$1"; }
answer() { jq -cn --arg state "$1" --arg why "$2" '{state: $state, why: $why}'; }

[ "$(field version)" = 1 ] && [ "$(field ask)" = deploy ] || { echo "only deploys" >&2; exit 1; }
stage=$(field stage) commit=$(field commit) since=$(field since)

# Each promotion has its own time, so asking for the same commit later starts the script again.
run="$TRIB_ADAPTER_SCRIPT_STATE/$stage-$commit-$since"
mkdir -p "$TRIB_ADAPTER_SCRIPT_STATE"
if mkdir "$run" 2>/dev/null; then
  setsid sh -c '
    "$TRIB_ADAPTER_SCRIPT" "$1" "$2" >"$3/log" 2>&1 && code=0 || code=$?
    echo "$code" >"$3/code.new" && mv "$3/code.new" "$3/code"
  ' release "$stage" "$commit" "$run" </dev/null >/dev/null 2>&1 &
  echo $! >"$run/pid"
fi

last=$(tail -n 1 "$run/log" 2>/dev/null || true)
if [ -e "$run/code" ]; then
  [ "$(cat "$run/code")" = 0 ] && answer deployed "" || answer failed "$last"
elif kill -0 "$(cat "$run/pid" 2>/dev/null || echo $$)" 2>/dev/null; then
  answer deploying "$last"
else
  answer failed "the script was cut off, so look there before you promote again"
fi
```

Make both executable on the machine that runs `trib watch`, put `trib-deploy-script` on its
`PATH`, and set these before you start it:

```sh
export TRIB_ADAPTER_SCRIPT=/usr/local/bin/release-shop
export TRIB_ADAPTER_SCRIPT_STATE=/var/lib/trib/releases
export TRIB_ADAPTER_STORE_KEY=... TRIB_ADAPTER_OCTOPUS_KEY=...
export SHOP=https://deploy.example.com
```

Keep `TRIB_ADAPTER_SCRIPT_STATE` on a disk that survives a restart. If it is lost during a release,
the script starts again.

Variables that begin with `TRIB_ADAPTER_` don't reach your checks. Install the script on the machine
instead of running it from the repository, because it gets the keys, and anyone who can land work
can change what is in the repository.

## 3. Name it in trib.yaml

```yaml
  - name: production
    environment: https://www.example.com/version
    deploy: script
    checks: [production-up]
```

`environment` has to answer with the full hash of the commit that runs there. Then promote:

```
$ trib promote -from d5f8ce69 production 5db743e8
asked for 5db743e8 on production
deploying 5db743e8, asked by Ann: deployment 7 of 2026.12.5db743e8 is running
production runs 5db743e8, and it passed there
```

## If something goes wrong

| What you see | What it means |
|---|---|
| `failed`, with the last line of the script | The script failed. The whole output is in `log`, in the folder of that release |
| `failed: the script was cut off` | It ended without saying how, for example because the machine restarted. See what your deployment tool says before you promote again |
| `script says it is there, but the environment says that it runs …` | The script is done, and the app still answers with another commit. TRIB keeps asking until 30 minutes are over |
| `trib-deploy-script isn't installed on this machine` | `trib-deploy-script` isn't on the `PATH` of `trib watch` |
