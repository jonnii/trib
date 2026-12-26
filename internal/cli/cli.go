// Package cli parses TRIB commands and maps their results to exit codes.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/jonnii/trib/internal/engine"
	"github.com/jonnii/trib/skills"
)

func Main() {
	// A worker that is told to stop finishes what it has first, see closing.
	signals := []os.Signal{os.Interrupt}
	if len(os.Args) < 2 || os.Args[1] != "work" {
		signals = append(signals, syscall.SIGTERM)
	}
	ctx, stop := signal.NotifyContext(context.Background(), signals...)
	err := run(ctx, os.Args[1:], os.Stdout)
	stop()
	if code := exitCode(err); code != 0 {
		fmt.Fprintln(os.Stderr, "trib:", err)
		os.Exit(code)
	}
}

// exitCode distinguishes an unsuccessful result (1) from an error running
// the command (2) and work that continues after the caller stops waiting (3).
func exitCode(err error) int {
	if err == nil || errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if _, ok := errors.AsType[engine.RejectionError](err); ok {
		return 1
	}
	if _, ok := errors.AsType[engine.PendingError](err); ok {
		return 3
	}
	return 2
}

type command struct {
	name, help string
	run        func(context.Context, *flag.FlagSet, []string) error
}

func (c command) usage() string {
	const local = "      -local                             use only this repository\n"
	const checks = "      -clean                             start checks from nothing\n      -jobs 2                            limit concurrent checks\n"
	const ref = "      -ref main                          select the target branch\n"
	switch c.name {
	case "commit":
		return c.help + checks
	case "run":
		return c.help + checks + local
	case "watch":
		return c.help + ref + "      -stage name                        follow a single stage\n" + checks + local
	case "start", "drop", "cleanup":
		return c.help + ref
	case "promote", "releases", "serve", "tui", "adapter":
		return c.help + ref + local
	case "reconcile", "status", "conflicts", "explain", "times", "tests", "bottlenecks", "events", "evidence":
		return c.help + local
	}
	return c.help
}

var commands = []command{
	{"init", `  trib init                              draft a trib.yaml from what the project's CI
                                         or its tools run, and add the skill for coding
                                         agents; it commits nothing
      -mise task[,task...]               choose mise tasks instead of detecting checks.
                                         Repeat for separate checks. Tasks in one flag
                                         run in order in the same checkout.
`, initCommand},
	{"start", `  trib start "what it is"                show that work on the current branch has begun,
                                         before there is anything to push
`, branchCommand},
	{"drop", `  trib drop                              stop showing it, if it won't land; its commits
                                         stay, and pushing another brings it back
`, branchCommand},
	{"commit", `  trib commit [-stage name] -m message   check the staged files, then commit
                                         them with the evidence attached; stops at the
                                         first failure, and run again shows the rest
      -shadow                            record predicted inputs for evidence -stats
      -ref main                          the branch the work is for, to warn about
                                         conflicts with it and with others' work
      -wait 90s                          stop waiting after this long, with exit
                                         status 3; the checks go on, and the same
                                         command waits for them and commits
      -skip test,soak -why "reason"      leave these checks out, for a hotfix that can't
                                         wait for them; they run after it has landed
`, commitCommand},
	{"land", `  trib land [-ref main] [-m title]       hand over the current branch to be merged
                                         into main, and say where it is in line; go on
                                         with other work meanwhile, and the next trib
                                         command says if it was handed back
      -wait 90s                          wait this long for it to land; exit status 3
                                         means that it is still queued
      -again                             hand over the same commits once more after they
                                         were handed back
      --stack                            land the whole stack below this branch at once,
                                         and wait for that
      --stack --dry-run                  show its members and what is missing
      --stack --resume PR                resume a combined PR from any clone
      --stack --abort                    withdraw it and put the stack back
      -hotfix production                 put it on top of what that stage runs, instead of
                                         on main, and wait for that; trib then merges it
                                         into main too
      -answer "..."                      answer a question that the stage asks about
                                         hotfixes; once for each, in their order
      -no-wait                           don't wait for a stack or a hotfix either
`, landCommand},
	{"prioritize", `  trib prioritize [-ref main] [branch]   put a change before all others in the queue, only
                                         if a person asked for that; without a branch,
                                         it hands over the current one if needed
      -by "Ann"                          who asked for it
      -why "reason"                      show this with it
      -undo                              let it wait its turn again
`, prioritizeCommand},
	{"pause", `  trib pause [-ref main]                 land nothing until trib resume, only if a person
                                         asked for that; work can still be handed over,
                                         checks that run finish, and hotfixes go through
      -new                               take no new work instead, and land what is in
                                         line; add -landing to pause both
      -by "Ann"                          who asked for it
      -why "reason"                      show this to everybody who waits
`, pauseCommand},
	{"resume", `  trib resume [-ref main]                end what trib pause began, only if a person asked
                                         for that; -landing or -new ends just one
      -by "Ann"                          who asked for it
`, pauseCommand},
	{"hotfix", `  trib hotfix [-ref main] stage [branch] make a branch for a hotfix, off what the stage's
                                         environment runs; without a branch, show the
                                         hotfixes there and whether main has them
`, branchCommand},
	{"run", `  trib run [-ref main] [-stage name]     check the newest commit, skipping what
                                         has evidence, and move the stage's tag
`, verifyCommand},
	{"watch", `  trib watch [-every 10s]                keep doing that as new commits arrive;
                                         takes the same flags as run; without
                                         -stage, it follows every stage
      -land                              also land the work handed over by trib
                                         land, together if they pass together
      -batch 64                          cap requests per landing (0 for no cap)
      -split-concurrency 8               investigate a failed batch in up to eight
                                         parts at once (default 1, requires -land)
      -ahead-min 6                       minimum requests for the next batch
      -ahead                             try the next batch while one is still being
                                         checked, as if that had landed, on workers
                                         that are idle; needs -land and -workers
      -drain 20s                         finish the active landing for up to 20s on shutdown
      -revert                            also take out commits that break a check;
                                         needs -land
      -quarantine                        also keep work landing when a check breaks,
                                         by quarantining what may have broken it;
                                         needs -land
      -page https://...                  also carry out what people promote on that page;
                                         needs its password in TRIB_PASSWORD
      -check-user name                   run the checks as another user, who
                                         can't read your credentials; needs root
      -workers :7338                     run the checks on the workers that connect to that
                                         address, and none here; they need the same
                                         TRIB_WORK_PASSWORD
      -scale 1-4                         start and stop workers as there is work, within
                                         these limits
      -scale-with local                  with this adapter, trib-workers-local
      -clean-every 1h                    how often to check from nothing what has
                                         already passed; 0 for never
`, verifyCommand},
	{"work", `  trib work -for http://...:7338         run checks for the trib watch at that address, in a
                                         clone or an empty repository; it fetches from there
      -take fast=4,soak=3                how many checks of which stages to run at once;
                                         other=1 is for the rest, and all if left out;
                                         release=1 takes only the steps of deployments
      -most 5                            how many at once in all
      -check-user name                   as for trib watch
      -with "mise exec --"               run each check through this command, which gives
                                         it the tools that the project asks for
`, workCommand},
	{"reconcile", `  trib reconcile [-ref main] [-json] [branch ...]
                                         refresh the queue and show local tips and their
                                         pending ancestors. Defaults to the current branch.
`, reconcileCommand},
	{"tui", `  trib tui                               follow the queue, checks and workers in a terminal
      -demo                              explore sample data without opening a repository
`, tuiCommand},
	{"status", `  trib status [-ref main] [-json]        show each stage's tag, what's missing,
                                         what is being checked, what is waiting and
                                         what is being worked on
`, inspectCommand},
	{"conflicts", `  trib conflicts [-ref main] [-json]     preview HEAD against the target and other
                                         branches, showing conflicts and shared files
`, inspectCommand},
	{"cleanup", `  trib cleanup -dry-run [-json]          show which branches trib watch -land would delete
                                         now that they landed, when, and which stay
`, cleanupCommand},
	{"events", `  trib events [-ref main] [-json]        show what happened, oldest first: work, checks,
                                         landings, tags and promotions
      -n 50                              how many of the last ones
      -follow                            keep showing them as they happen; with the page's
                                         address in TRIB_PAGE, it listens there
`, inspectCommand},
	{"evidence", `  trib evidence [-ref main] [commit]     show which checks passed on a commit, or else on
                                         HEAD, and where that is written down
      -in-toto                           print an in-toto test result for each pass, for
                                         other tools to sign or to check
      -stats                             explain reuse and reruns in recent landings
      -n 100, -since 2h                  limit -stats by run count or age
      -without 'dir/*.go'                estimate reuse if these files could be left out
                                         of checks, repeat for more patterns
      -json                              print -stats for programs
`, evidenceCommand},
	{"explain", `  trib explain [-ref main] [-json]       show all there is to know about what is
                                         broken or was handed back: the output, the
                                         suspects and how to reproduce it
      -only name                         leave out all that isn't about that branch
                                         or commit
`, inspectCommand},
	{"promote", `  trib promote stage [commit]            show what a stage's environment would get if it ran
                                         that commit, or else the newest one that is ready,
                                         and how far each change was checked
      -from commit                       do it, in place of the commit that runs there now;
                                         also goes back to an older one
      -json                              show it for programs
      -wait 90s, -no-wait                wait at most this long, or not at all
`, promoteCommand},
	{"releases", `  trib releases stage                    show what went to a stage's environment, newest
                                         first: when, who promoted it and each change that
                                         came with it
      -n 10                              how many of the last ones
      -json                              show it for programs, with the files of each change
`, releasesCommand},
	{"times", `  trib times [-ref main]                 show how long recent checks took, how long work
                                         waited to land and what was broken
`, inspectCommand},
	{"tests", `  trib tests [-ref main]                 show which tests fail at random, got slower or
                                         never run, for checks that say in trib.yaml where
                                         their test reports are
      -json                              show it for programs
      mute NAME -why "reason"            have the failures of a test that fails at random
                                         not count for 7 days; it still runs
      unmute NAME                        have them count again
      -by "Ann"                          who asked for mute or unmute
      -check name                        mute or unmute it only in this check
`, testsCommand},
	{"bottlenecks", `  trib bottlenecks [-ref main]           show where the time goes that work takes to land,
                                         and what would make it land sooner, by going
                                         through the last landing runs again
      -n 100                             how many runs to look at, so that it stays quick
                                         however busy the branch is
      -since 2h                          only runs that began in this time, such as after
                                         a change to the checks
      -if test=30s, -if 'test*=50%'      how long runs would take if checks took that long,
                                         or that part of their time; can be repeated
      -json                              show it for programs
`, bottlenecksCommand},
	{"adapter", `  trib adapter check forge github        run trib-forge-github the way that trib does, and
                                         say which rules for adapters it keeps to; this
                                         only asks, and also goes for stacks, deploy and
                                         workers
      -stage production                  the stage to ask a deploy adapter about, instead
                                         of those that name it in trib.yaml
`, adapterCommand},
	{"serve", `  trib serve [-addr 127.0.0.1:7337]      show the same on a web page; to let other
                                         machines in, set TRIB_PASSWORD
      -people name                       let people sign in with their own account, with
                                         the adapter trib-people-<name>
`, inspectCommand},
	{"host", `  trib host [-addr 127.0.0.1:7337]       look after several projects, with one page for
                                         all; each has its own trib watch, and workers
                                         run the checks
      -dir trib-host                     where to keep its settings and clones
      -connect name                      let people connect accounts on the page, with the
                                         adapter trib-connect-<name>
`, hostCommand},
	{"profile", `  trib profile cpu|heap|trace|goroutines [-of watch]
                                         look into the trib watch that runs in this clone, or
                                         with -of the trib work or serve; for go tool pprof,
                                         or go tool trace for a trace; goroutines are text
      -for 10s                           how long to look, for cpu and trace
`, profileCommand},
	{"guard", `  trib guard [on|off]                    say whether this clone's git hooks keep work from
                                         going around trib, or turn them on or off: one
                                         refuses a push to main, and one says which checks
                                         a commit has no pass for
      -ref main                          the branch that work lands on; flags go first
      -run script/trib                   what the hooks run, if not the trib on the PATH
`, guardCommand},
	{"skill", `  trib skill                             print a skill for coding agents, as SKILL.md
`, skillCommand},
}

var usage = overview()

func overview() string {
	var b strings.Builder
	b.WriteString(`trib verifies commits and marks how far verification has got.

To get work onto main, make a branch and stage your changes, then run
  trib commit -m "what it does"
  trib land

`)
	for _, cmd := range commands {
		b.WriteString(cmd.help)
	}
	b.WriteString(`
If there is a remote named origin, trib uses its branch and its tags, and
pushes the tags it moves. Add -local to use only this repository.
Without -stage, trib uses the first stage in trib.yaml.
Checks start from the files that git ignores in their own last run. Add -clean to
commit, run or watch to start from nothing.
They run as many checks at once as the machine has cores. Add -jobs 2 to run fewer, if the
checks keep all cores busy themselves.
Commands say what to do next, and never ask anything. Exit status is 1 if a check failed
or work was handed back, 2 if trib couldn't get an answer, and 3 if checks
are still running or work is still queued.
`)
	return b.String()
}

func run(ctx context.Context, args []string, help io.Writer) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || (args[0] == "help" && len(args) == 1) {
		fmt.Fprint(help, usage)
		return nil
	}
	if args[0] == "help" {
		if len(args) != 2 {
			return errors.New("usage: trib help [command]")
		}
		args = []string{args[1], "--help"}
	}
	for _, cmd := range commands {
		if cmd.name != args[0] {
			continue
		}
		flags := flag.NewFlagSet(cmd.name, flag.ContinueOnError)
		flags.Usage = func() { fmt.Fprint(flags.Output(), cmd.usage()) }
		if len(args) == 2 && (args[1] == "--help" || args[1] == "-h") {
			fmt.Fprint(help, cmd.usage())
			return nil
		}
		return cmd.run(ctx, flags, args[1:])
	}
	return fmt.Errorf("unknown command %q, see trib help", args[0])
}

func parse(flags *flag.FlagSet, args []string) error {
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	return nil
}

func skillCommand(_ context.Context, flags *flag.FlagSet, args []string) error {
	if err := parse(flags, args); err != nil {
		return err
	}
	fmt.Print(skills.Trib)
	return nil
}
