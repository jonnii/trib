# trib

trib verifies commits and marks how far verification has got. It is meant to
grow into a self-hosted alternative to GitHub Actions for repositories where
agents write most of the commits. This first version does just enough to check
itself.

- **Evidence.** `trib commit` runs your checks on the staged files and records
  each pass in the commit message. Checks with evidence aren't run again.
- **Confidence tags.** `trib run` checks the newest commit on main and, if it
  passes, moves a tag such as `confidence/fast` to it.

## Use

Install with `go install github.com/jonnii/trib@latest`. It needs git 2.32 or
newer, and Linux or macOS. Then commit a `trib.yaml`:

```yaml
checks:
  vet: go vet ./...
  test: go test ./...

stages:
  - name: fast
    checks: [vet, test]
```

```
trib commit -m "Add a thing"   # check the staged files, then commit them
trib run                       # check main and move confidence/fast
trib status                    # show the tag and what is missing
```

Each check runs in its own clean checkout, so files that aren't committed,
including ignored ones such as `node_modules`, aren't there.

## Evidence

```
Trib-Evidence: test passed key=5f0c… run=3.2s
```

The key is a hash of the commit's files and the check's command. It survives
rewording, squashing and rebasing as long as the files end up the same. If any
file or the command changes, the check runs again. The key doesn't cover the
machine or its tool versions.

Evidence is trusted, not signed. Anyone who can write a commit message can claim
a pass, so don't rely on it for commits from people you don't trust.

## Tags stay local

trib doesn't push tags. If you push one yourself, others need
`git fetch --tags --force` to see it move, because git won't update a tag it
already has.

## Developing trib

Use `script/trib` in place of `trib`. It builds the version at
`confidence/fast`, the last one to pass, so a broken change can't approve itself.
