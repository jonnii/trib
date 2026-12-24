// Package cli parses Trib commands and maps their results to exit codes.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/jonnii/trib/internal/engine"
	"github.com/jonnii/trib/internal/server"
	"github.com/jonnii/trib/skills"
)

const usage = `trib verifies commits and marks how far verification has got.

To get work onto main, make a branch and stage your changes, then run
  trib commit -m "what it does"
  trib land

  trib start "what it is"                show that work on the current branch has begun,
                                         before there is anything to push
  trib drop                              stop showing it, if it won't land; its commits
                                         stay, and pushing another brings it back
  trib commit [-stage name] -m message   check the staged files, then commit
                                         them with the evidence attached; stops at the
                                         first failure, and run again shows the rest
      -wait 90s                          stop waiting after this long, with exit
                                         status 3; the checks go on, and the same
                                         command waits for them and commits
      -skip test,soak -why "reason"      leave these checks out, for a hotfix that can't
                                         wait for them; they run after it has landed
  trib land [-ref main] [-m title]       hand over the current branch to be merged
                                         into main, and wait until it has landed
                                         or been handed back
      -wait 90s                          stop waiting after this long, with exit
                                         status 3; the work stays in line, and trib
                                         land goes on waiting for it
      --stack                            prepare a Stackit consolidation and land it
      --stack --dry-run                  show members without opening a PR
      --stack --resume PR                resume a queued or landed PR from any clone
      --stack --abort                    withdraw and abandon the prepared PR
      -no-wait                           hand it over and leave, with status 0
      -hotfix production                 put it on top of what that stage runs, instead of
                                         on main; trib then merges it into main too
  trib hotfix [-ref main] stage [branch] make a branch for a hotfix, off what the stage's
                                         environment runs; without a branch, show the
                                         hotfixes there and whether main has them
  trib run [-ref main] [-stage name]     check the newest commit, skipping what
                                         has evidence, and move the stage's tag
  trib watch [-every 10s]                keep doing that as new commits arrive;
                                         takes the same flags as run; without
                                         -stage, it follows every stage
      -land                              also land the work handed over by trib
                                         land, together if they pass together
      -lookahead                         try one check of the next merge on an idle worker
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
  trib work -for http://...:7338         run checks for the trib watch at that address, in a
                                         clone or an empty repository; it fetches from there
      -take fast=4,soak=3                how many checks of which stages to run at once;
                                         other=1 is for the rest, and all if left out
      -most 5                            how many at once in all
      -check-user name                   as for trib watch
  trib status [-ref main] [-json]        show each stage's tag, what's missing,
                                         what is being checked, what is waiting and
                                         what is being worked on
  trib conflicts [-ref main] [-json]     preview HEAD against the target and other
                                         branches, showing conflicts and shared files
  trib events [-ref main] [-json]        show what happened, oldest first: work, checks,
                                         landings, tags and promotions
      -n 50                              how many of the last ones
      -follow                            keep showing them as they happen
  trib explain [-ref main] [-json]       show all there is to know about what is
                                         broken or was handed back: the output, the
                                         suspects and how to reproduce it
      -only name                         leave out all that isn't about that branch
                                         or commit
  trib promote stage [commit]            show what a stage's environment would get if it ran
                                         that commit, or else the newest one that is ready,
                                         and how far each change was checked
      -from commit                       do it, in place of the commit that runs there now;
                                         also goes back to an older one
      -json                              show it for programs
      -wait 90s, -no-wait                as for trib land
  trib times [-ref main]                 show how long recent checks took, how long work
                                         waited to land and what was broken
  trib serve [-addr 127.0.0.1:7337]      show the same on a web page; to let other
                                         machines in, set TRIB_PASSWORD
  trib skill                             print a skill for coding agents, as SKILL.md

If there is a remote named origin, trib uses its branch and its tags, and
pushes the tags it moves. Add -local to use only this repository.
Without -stage, trib uses the first stage in trib.yaml.
Checks start from the files that git ignores in their own last run. Add -clean to
commit, run or watch to start from nothing.
They run as many checks at once as the machine has cores. Add -jobs 2 to run fewer, if the
checks keep all cores busy themselves.
Commands say what to do next, and never ask anything. Exit status is 1 if a check failed
or work was handed back, 2 if trib couldn't get an answer, and 3 if checks
are still running or work is still in line.
`

func Main() {
	// A worker that is told to stop finishes what it has first, see closing.
	signals := []os.Signal{os.Interrupt}
	if len(os.Args) < 2 || os.Args[1] != "work" {
		signals = append(signals, syscall.SIGTERM)
	}
	ctx, stop := signal.NotifyContext(context.Background(), signals...)
	defer stop()
	err := run(ctx, os.Args[1:])
	switch {
	case err == nil:
	case errors.Is(err, flag.ErrHelp):
	case errors.Is(err, engine.ErrChecksFailed), errors.Is(err, engine.ErrReturned), errors.Is(err, engine.ErrRefused):
		fmt.Fprintln(os.Stderr, "trib:", err)
		os.Exit(1)
	case errors.Is(err, engine.ErrWaiting), errors.Is(err, engine.ErrChecking), errors.Is(err, engine.ErrPromoting):
		fmt.Fprintln(os.Stderr, "trib:", err)
		os.Exit(3)
	default:
		fmt.Fprintln(os.Stderr, "trib:", err)
		os.Exit(2)
	}
}

type messages []string

func (m *messages) String() string     { return "" }
func (m *messages) Set(s string) error { *m = append(*m, s); return nil }

func run(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Print(usage)
		return nil
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.Usage = func() { fmt.Fprint(flags.Output(), usage) }
	var ref, stage, checkUser string
	var workers, watcher, taking, scale, scaleWith string
	var most int
	var addr string
	var title, only, from, page, hotfix, skip, why string
	var follow bool
	var last int
	var stack, preview, abort, lookahead bool
	var resume int
	var local, asJSON, landing, reverting, quarantining, noWait, clean, worker bool
	var every, cleanEvery, limit, drain time.Duration
	var msgs messages
	jobs := runtime.NumCPU()
	switch args[0] {
	case "commit":
		flags.StringVar(&stage, "stage", "", "")
		flags.BoolVar(&clean, "clean", false, "")
		flags.IntVar(&jobs, "jobs", jobs, "")
		flags.Var(&msgs, "m", "")
		flags.DurationVar(&limit, "wait", 0, "")
		flags.StringVar(&skip, "skip", "", "")
		flags.StringVar(&why, "why", "", "")
		flags.BoolVar(&worker, "worker", false, "") // for trib itself, see steps.go
	case "start", "drop":
		flags.StringVar(&ref, "ref", "main", "")
	case "hotfix":
		flags.StringVar(&ref, "ref", "main", "")
	case "land":
		flags.IntVar(&resume, "resume", 0, "")
		flags.BoolVar(&stack, "stack", false, "")
		flags.BoolVar(&preview, "dry-run", false, "")
		flags.BoolVar(&abort, "abort", false, "")
		flags.StringVar(&ref, "ref", "main", "")
		flags.StringVar(&hotfix, "hotfix", "", "")
		flags.StringVar(&title, "m", "", "")
		flags.BoolVar(&noWait, "no-wait", false, "")
		flags.DurationVar(&limit, "wait", 0, "")
	case "promote":
		flags.StringVar(&ref, "ref", "main", "")
		flags.StringVar(&from, "from", "", "")
		flags.BoolVar(&asJSON, "json", false, "")
		flags.BoolVar(&noWait, "no-wait", false, "")
		flags.DurationVar(&limit, "wait", 0, "")
		flags.BoolVar(&local, "local", false, "")
	case "run", "watch":
		if args[0] == "watch" {
			flags.DurationVar(&every, "every", 10*time.Second, "")
			flags.BoolVar(&lookahead, "lookahead", false, "")
			flags.DurationVar(&drain, "drain", 0, "")
			flags.DurationVar(&cleanEvery, "clean-every", time.Hour, "")
			flags.BoolVar(&landing, "land", false, "")
			flags.BoolVar(&reverting, "revert", false, "")
			flags.BoolVar(&quarantining, "quarantine", false, "")
			flags.StringVar(&checkUser, "check-user", "", "")
			flags.StringVar(&page, "page", "", "")
			flags.StringVar(&workers, "workers", "", "")
			flags.StringVar(&scale, "scale", "", "")
			flags.StringVar(&scaleWith, "scale-with", "", "")
		}
		flags.BoolVar(&clean, "clean", false, "")
		flags.IntVar(&jobs, "jobs", jobs, "")
		flags.StringVar(&ref, "ref", "main", "")
		flags.StringVar(&stage, "stage", "", "")
		flags.BoolVar(&local, "local", false, "")
	case "status", "conflicts", "explain", "times", "serve", "events":
		switch args[0] {
		case "serve":
			flags.StringVar(&addr, "addr", "127.0.0.1:7337", "")
		case "events":
			flags.BoolVar(&asJSON, "json", false, "")
			flags.BoolVar(&follow, "follow", false, "")
			flags.IntVar(&last, "n", 50, "")
		case "status", "conflicts", "explain":
			flags.BoolVar(&asJSON, "json", false, "")
			if args[0] == "explain" {
				flags.StringVar(&only, "only", "", "")
			}
		}
		flags.StringVar(&ref, "ref", "main", "")
		flags.BoolVar(&local, "local", false, "")
	case "work":
		flags.StringVar(&watcher, "for", "", "")
		flags.StringVar(&taking, "take", "", "")
		flags.IntVar(&most, "most", 0, "")
		flags.StringVar(&checkUser, "check-user", "", "")
	case "skill":
	default:
		return fmt.Errorf("unknown command %q, see trib help", args[0])
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if args[0] == "start" {
		if flags.NArg() != 1 {
			return errors.New("start needs a title in quotes, such as trib start \"Show pull requests\"")
		}
		title = flags.Arg(0)
	} else if args[0] == "promote" {
		if flags.NArg() < 1 || flags.NArg() > 2 {
			return errors.New("promote needs the name of a stage, and then maybe a commit, such as trib promote production; flags go first")
		}
	} else if args[0] == "hotfix" {
		if flags.NArg() < 1 || flags.NArg() > 2 {
			return errors.New("hotfix needs the name of a stage, and then maybe one for a new branch, such as trib hotfix production fix/login; flags go first")
		}
	} else if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	if args[0] == "skill" {
		fmt.Print(skills.Trib)
		return nil
	}

	resumeSet := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "resume" {
			resumeSet = true
		}
	})
	if resumeSet && (!stack || resume <= 0 || preview || abort || noWait || title != "") {
		return errors.New("use land --stack --resume PR with a positive PR number and optionally -ref or -wait")
	}
	if stack && hotfix != "" {
		return errors.New("choose either --stack or --hotfix")
	}
	if (preview || abort) && !stack || preview && abort {
		return errors.New("use --dry-run or --abort with land --stack")
	}
	if last < 0 {
		return errors.New("-n can't be less than zero")
	}
	if args[0] == "watch" && every <= 0 {
		return errors.New("-every must be more than zero")
	}
	if limit < 0 || limit > 0 && noWait {
		return errors.New("-wait must be more than zero, and can't go with -no-wait")
	}
	if jobs < 1 {
		return errors.New("-jobs must be at least 1")
	}
	if landing && local {
		return errors.New("-land needs a remote, so it can't go with -local")
	}

	if lookahead && (!landing || workers == "") {
		return errors.New("-lookahead needs -land and -workers")
	}
	if drain < 0 {
		return errors.New("-drain needs a nonnegative duration")
	}
	if reverting && !landing {
		return errors.New("-revert needs -land")
	}
	if quarantining && !landing {
		return errors.New("-quarantine needs -land")
	}

	var take map[string]int
	if args[0] == "work" {
		if most < 0 {
			return errors.New("-most must be at least 1")
		}
		if taking == "" {
			taking = engine.Other + "=" + strconv.Itoa(max(most, 1))
			if most == 0 {
				taking = engine.Other + "=" + strconv.Itoa(jobs)
			}
		}
		var err error
		if take, err = engine.ParseTake(taking); err != nil {
			return err
		}
		if most == 0 {
			for _, n := range take {
				most += n
			}
		}
	}

	t, err := engine.Open(".", os.Stdout, engine.Options{
		Jobs: jobs, CheckUser: checkUser, Local: local, Revert: reverting,
		Quarantine: quarantining, Clean: clean, CleanEvery: cleanEvery, Drain: drain, Lookahead: lookahead,
	})
	if err != nil {
		return err
	}
	if workers != "" {
		if err := t.Workers(workers, os.Getenv(engine.WorkPasswordVariable)); err != nil {
			return err
		}
	}
	if (scale != "") != (scaleWith != "") {
		return errors.New("-scale and -scale-with need each other")
	}
	if scale != "" {
		limits, err := engine.ParseScale(scale)
		if err != nil {
			return err
		}
		if err := t.Scale(scaleWith, limits); err != nil {
			return err
		}
	}
	if page != "" {
		if local || stage != "" {
			return errors.New("-page can't go with -local or -stage")
		}
		if err = t.WatchPage(page, os.Getenv(engine.PasswordVariable)); err != nil {
			return err
		}
	}
	switch args[0] {
	case "commit":
		if err := t.Skip(skip, why); err != nil {
			return err
		}
		if worker {
			return t.CheckStaged(ctx, stage)
		}
		if len(msgs) == 0 {
			return errors.New("commit needs a message, with -m")
		}
		var gitArgs []string
		for _, m := range msgs {
			gitArgs = append(gitArgs, "-m", m)
		}
		return t.CommitInSteps(ctx, stage, gitArgs, limit, func() *exec.Cmd {
			self, err := os.Executable()
			if err != nil {
				self = os.Args[0]
			}
			return exec.Command(self, "commit", "-worker", "-stage", stage, "-jobs", strconv.Itoa(jobs), fmt.Sprintf("-clean=%t", clean), "-skip", skip, "-why", why)
		})
	case "start":
		return t.Start(ctx, ref, title)
	case "drop":
		return t.Drop(ctx, ref)
	case "hotfix":
		return t.Hotfix(ctx, ref, flags.Arg(0), flags.Arg(1))
	case "land":
		if resumeSet {
			return t.ResumeStack(ctx, ref, resume, limit, 3*time.Second)
		}
		if stack {
			return t.LandStack(ctx, ref, title, !noWait, preview, abort, limit, 3*time.Second)
		}
		if hotfix != "" {
			return t.LandHotfix(ctx, ref, hotfix, title, !noWait, limit, 3*time.Second)
		}
		return t.Land(ctx, ref, title, !noWait, limit, 3*time.Second)
	case "promote":
		return t.Promote(ctx, ref, flags.Arg(0), flags.Arg(1), from, asJSON, !noWait, limit, 3*time.Second)
	case "run":
		return t.Run(ctx, ref, stage)
	case "work":
		ctx, closing := closing(ctx)
		return t.Work(ctx, closing, watcher, os.Getenv(engine.WorkPasswordVariable), take, most)
	case "watch":
		return t.Watch(ctx, ref, stage, every, landing)
	case "conflicts":
		return t.Conflicts(ctx, ref, asJSON)
	case "explain":
		return t.Explain(ctx, ref, only, asJSON)
	case "events":
		return t.SayEvents(ctx, ref, last, asJSON, follow, 3*time.Second)
	case "times":
		return t.Times(ctx, ref)
	case "serve":
		return server.Serve(ctx, t, os.Stdout, ref, addr, os.Getenv(engine.PasswordVariable))
	default:
		if asJSON {
			return t.StatusJSON(ctx, ref)
		}
		return t.Status(ctx, ref)
	}
}

// closing returns a context that is cancelled when somebody asks this program to stop, and one
// that is cancelled when they ask again, or when ctx is.
func closing(ctx context.Context) (now, soon context.Context) {
	now, stopNow := context.WithCancel(ctx)
	soon, stopSoon := context.WithCancel(now)
	asked := make(chan os.Signal, 2)
	signal.Notify(asked, syscall.SIGTERM)
	go func() {
		<-asked
		stopSoon()
		<-asked
		stopNow()
	}()
	return now, soon
}
