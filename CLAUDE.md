@AGENTS.md

## Keep the evidence with the commit

Use `script/trib commit -wait 90s -m "Describe the change"` after staging your
files, including in a cloud session and for follow-up commits. This runs the
checks and records their results so landing can reuse them. Running the same
tests by hand and then using `git commit` leaves landing without those results.

If the wait expires (exit 3), repeat the same command. The checks are still
running. If a check fails, follow [the TRIB skill](skills/trib/SKILL.md).
If this machine can't run a check, say which check and why when reporting
the work. Never add evidence trailers by hand.
