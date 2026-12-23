# Your first verified commit

Try TRIB in a new local repository. You'll run one check, inspect its evidence and see the same check skipped when TRIB verifies `main`. You need Go, Git 2.38 or newer with a configured author, and Linux or macOS.

## Install the CLI

```sh
go install github.com/jonnii/trib@latest
trib help
```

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

Look for a `Trib-Evidence: greeting passed` trailer in the message. It records which files and command passed.

## Verify main

```sh
trib run -local
trib status -local
```

The output should say `skip` for the greeting check and show `confidence/fast` at your new commit. The files and command still match the evidence. Using `-local` keeps the tag in this repository.

Ready to work with a team? [Configure your own checks](setup.md) and [set up a merge queue](landing.md#landing-work).
