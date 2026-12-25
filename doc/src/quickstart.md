# Your first verified commit

Try TRIB in a new local repository. You'll run one check, inspect its evidence and see the same check skipped when TRIB verifies `main`. You need Go, Git 2.38 or newer with a configured author, and Linux or macOS.

## Install the CLI

```sh
go install github.com/jonnii/trib@latest
trib help
```

This installs the latest tagged release. The [CLI reference](cli.md) follows `main`, which may have newer commands. Use `go install github.com/jonnii/trib@main` to follow that version.

If your shell can't find `trib`, add Go's install directory to your PATH. By default that's `$(go env GOPATH)/bin`.

## Define one check

Start with a commit that defines a stage named `fast`. Its only check looks for a line containing exactly `hello`.

```sh
git init -b main trib-demo
cd trib-demo
cat > trib.yaml <<'EOF'
checks:
  greeting: grep -qx hello greeting.txt

stages:
  - name: fast
    checks: [greeting]
EOF
git add trib.yaml
git commit -m "Configure trib"
```

## Check a change

```sh
echo hello > greeting.txt
git add greeting.txt
trib commit -m "Check the greeting"
git log -1 --format=%B
```

Look for a `Trib-Evidence: greeting passed` trailer in the message. Its key identifies the input files and command that passed.

## Verify main

```sh
trib run -local
trib status -local
```

The output should say `skip` for the greeting check and show `confidence/fast` at your new commit. The files and command still match the evidence. Using `-local` keeps the tag in this repository.

## See a failure before it lands

Change the greeting and try to commit again.

```sh
echo goodbye > greeting.txt
git add greeting.txt
trib commit -clean -m "Update the greeting"
```

The check looks for `hello`, so the command exits with status 1. Your change stays staged. Run `git diff --cached` to inspect it. To keep the change and satisfy the check, put each greeting on its own line.

```sh
printf 'hello\ngoodbye\n' > greeting.txt
git add greeting.txt
trib commit -m "Add a farewell"
trib run -local
```

The new commit has its own evidence, and `confidence/fast` advances to it.

Ready to work with a team? [Configure your own checks](setup.md) and [set up a merge queue](landing.md#landing-work).
