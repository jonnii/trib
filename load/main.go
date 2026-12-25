// Command load finds out how the merge queue copes when many agents hand over work
// at once. It makes a copy of a repository in a temporary directory, lets one trib
// land work there while the agents hand it over, and then checks what reached main.
// Nothing it does reaches the repository it copied, or that one's remote.
package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"
)

type options struct {
	trib, repo                 string
	agents, each               int
	over, check, latency       time.Duration
	conflict, broken, clash    int
	flaky                      int
	parts, common, docs        int
	declare, evidence          bool
	breakAfter, fixAfter, stop time.Duration
	beside                     int
	downAfter, downFor         time.Duration
	args                       string
	seed                       int64
	keep, verbose              bool
}

func main() {
	var o options
	flag.StringVar(&o.trib, "trib", "", "the trib to test; by default, one built from the current directory")
	flag.StringVar(&o.repo, "repo", ".", "the repository to copy")
	flag.IntVar(&o.agents, "agents", 20, "how many agents work at the same time")
	flag.IntVar(&o.each, "each", 1, "how many branches each of them lands, one after another")
	flag.DurationVar(&o.over, "over", 0, "spread the agents' first branches over this long")
	flag.DurationVar(&o.check, "check", 5*time.Second, "how long the check takes")
	flag.DurationVar(&o.latency, "latency", 300*time.Millisecond, "added to each fetch and push, as if the remote were far away")
	flag.IntVar(&o.conflict, "conflict", 10, "percentage of branches that edit the same line")
	flag.IntVar(&o.broken, "broken", 10, "percentage of branches that fail the check")
	flag.IntVar(&o.clash, "clash", 0, "percentage of branches that pass alone but fail with another one")
	flag.IntVar(&o.flaky, "flaky", 0, "percentage of check runs that fail for no reason")
	flag.IntVar(&o.parts, "parts", 0, "split the code into this many parts, each with a check of its own")
	flag.IntVar(&o.common, "common", 15, "with -parts, percentage of branches that change code all parts use")
	flag.IntVar(&o.docs, "docs", 15, "with -parts, percentage of branches that change what no check needs")
	flag.BoolVar(&o.declare, "declare", false, "with -parts, have each check declare its files")
	flag.BoolVar(&o.evidence, "evidence", false, "agents run the checks before they hand over good work, with trib commit")
	flag.DurationVar(&o.breakAfter, "break-after", 0, "push a commit that breaks main this long after the start")
	flag.IntVar(&o.beside, "beside", 0, "push this many good commits along with the one that breaks main")
	flag.DurationVar(&o.downAfter, "down-after", 0, "make the check fail whatever it checks, this long after the start")
	flag.DurationVar(&o.downFor, "down-for", 20*time.Second, "how long that lasts")
	flag.DurationVar(&o.fixAfter, "fix-after", 20*time.Second, "hand over the fix this long after main breaks")
	flag.DurationVar(&o.stop, "timeout", 30*time.Minute, "give up after this long")
	flag.StringVar(&o.args, "watch", "", "more arguments for trib watch, such as -revert")
	flag.Int64Var(&o.seed, "seed", 1, "decides which agent does what")
	flag.BoolVar(&o.keep, "keep", false, "keep the copy, to look at it with trib status or trib serve")
	flag.BoolVar(&o.verbose, "v", false, "show what the watcher and the agents print")
	flag.Parse()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	ok, err := run(ctx, o)
	if err != nil {
		fmt.Fprintln(os.Stderr, "load:", err)
		os.Exit(2)
	}
	if !ok {
		os.Exit(1)
	}
}

// kind is what is wrong with a branch when it is first handed over.
type kind string

const (
	good     kind = "good"
	conflict kind = "conflict"
	broken   kind = "broken"
	clash    kind = "clash"
	fix      kind = "fix" // mends main
)

// work is one branch, from the first time it is handed over until it lands.
type work struct {
	name   string
	kind   kind
	at     string // the directory it changes
	pair   string // the two branches of a clash share this
	asked  time.Time
	took   time.Duration // zero until it lands
	landed time.Time
	back   []string // why it was handed back, each time
	wrong  []string // those that weren't its own fault
	err    error
}

// checkScript stands in for a repository's checks. It fails for the same reasons
// real ones do, and writes down each run. It looks in the directories it is given.
const checkScript = `#!/bin/sh
echo run >>"$LOAD_LOG"
sleep "$LOAD_CHECK"
if [ -e "$LOAD_DOWN" ]; then echo "the environment is down"; exit 1; fi
bad=$(find "$@" -name 'broken-*')
if [ -n "$bad" ]; then echo "$bad is broken"; exit 1; fi
for a in $(find "$@" -name 'clash-*-a'); do
	b=$(basename "$a" -a)-b
	if [ -n "$(find "$@" -name "$b")" ]; then echo "$a clashes with $b"; exit 1; fi
done
if [ $(($(od -An -N2 -tu2 /dev/urandom) % 100)) -lt "$LOAD_FLAKY" ]; then echo "failed for no reason"; exit 1; fi
`

const (
	dir    = "trib-load" // where the branches make their changes
	common = dir + "/common"
	docs   = dir + "/docs"
)

func part(n int) string { return fmt.Sprint(dir, "/part-", n+1) }

// config is the copy's trib.yaml.
func (o options) config() string {
	if o.parts == 0 {
		return "checks:\n  test: sh " + dir + "/check " + dir + "\n\nstages:\n  - name: fast\n    checks: [test]\n"
	}
	var checks strings.Builder
	var names []string
	for n := range o.parts {
		name := fmt.Sprint("part-", n+1)
		names = append(names, name)
		fmt.Fprintf(&checks, "  %s:\n    run: sh %s/check %s %s\n", name, dir, part(n), common)
		if o.declare {
			fmt.Fprintf(&checks, "    files: [%s/check, %s, %s]\n", dir, part(n), common)
		}
	}
	yaml := "checks:\n" + checks.String() + "\nstages:\n  - name: fast\n    checks: [" + strings.Join(names, ", ") + "]\n"
	if !o.declare {
		// Versions of trib without declared files only know this form.
		yaml = strings.ReplaceAll(yaml, ":\n    run: ", ": ")
	}
	return yaml
}

type load struct {
	options
	tmp, remote string
	env         []string
	start       time.Time

	// main was broken between these, if -break-after says so.
	broke, mended time.Time
}

func run(ctx context.Context, o options) (ok bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, o.stop)
	defer cancel()
	tmp, err := os.MkdirTemp("", "trib-load-")
	if err != nil {
		return false, err
	}
	if o.keep {
		fmt.Printf("the copy stays in %s\n", tmp)
	} else {
		defer os.RemoveAll(tmp)
	}
	l := &load{options: o, tmp: tmp, remote: filepath.Join(tmp, "remote.git")}
	l.env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=agent", "GIT_AUTHOR_EMAIL=agent@localhost",
		"GIT_COMMITTER_NAME=agent", "GIT_COMMITTER_EMAIL=agent@localhost",
		"XDG_CACHE_HOME="+filepath.Join(tmp, "cache"),
		"LOAD_LOG="+filepath.Join(tmp, "runs"),
		"LOAD_DOWN="+filepath.Join(tmp, "down"),
		fmt.Sprint("LOAD_CHECK=", o.check.Seconds()), fmt.Sprint("LOAD_FLAKY=", o.flaky))
	if err := l.copy(ctx); err != nil {
		return false, err
	}

	log, err := os.Create(filepath.Join(tmp, "watch.log"))
	if err != nil {
		return false, err
	}
	defer log.Close()
	watcher := l.command(ctx, filepath.Join(tmp, "watcher"), l.trib, append([]string{"watch", "-land"}, strings.Fields(o.args)...)...)
	watcher.Cancel = func() error { return watcher.Process.Signal(syscall.SIGTERM) }
	watcher.WaitDelay = 10 * time.Second
	watcher.Stdout, watcher.Stderr = log, log
	if o.verbose {
		watcher.Stdout, watcher.Stderr = os.Stdout, os.Stdout
	}
	if err := watcher.Start(); err != nil {
		return false, err
	}
	before := l.runs("runs")
	all := l.agentsWork(ctx)
	took := time.Since(l.start)
	runs := l.runs("runs") - before
	l.settle(ctx)
	watcher.Process.Signal(syscall.SIGTERM)
	watcher.Wait()
	if ctx.Err() != nil {
		fmt.Println("stopped before all of it landed")
	}
	return l.report(context.WithoutCancel(ctx), all, took, runs)
}

// copy makes the remote that everything here shares, and the clones.
func (l *load) copy(ctx context.Context) error {
	top, err := l.git(ctx, l.repo, "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	if l.trib == "" {
		l.trib = filepath.Join(l.tmp, "trib")
		if out, err := exec.CommandContext(ctx, "go", "build", "-o", l.trib, "./apps/trib").CombinedOutput(); err != nil {
			return fmt.Errorf("building trib: %w\n%s", err, out)
		}
	} else if l.trib, err = filepath.Abs(l.trib); err != nil {
		return err
	}
	seed := filepath.Join(l.tmp, "seed")
	for _, args := range [][]string{
		{"init", "--quiet", "--bare", "--initial-branch=main", l.remote},
		// Push from the original, rather than clone it, so that the copy can't know
		// where it came from.
		{"-C", top, "push", "--quiet", "--no-verify", l.remote, "HEAD:refs/heads/main"},
		{"clone", "--quiet", l.remote, seed},
	} {
		if _, err := l.git(ctx, l.tmp, args...); err != nil {
			return err
		}
	}
	files := map[string]string{"trib.yaml": l.config(), dir + "/check": checkScript, dir + "/shared": "nobody\n"}
	if l.parts > 0 {
		files[common+"/start"] = ""
		for n := range l.parts {
			files[part(n)+"/start"] = ""
		}
	}
	for name, content := range files {
		if err := write(seed, name, content); err != nil {
			return err
		}
	}
	for _, args := range [][]string{
		{"add", "--force", "trib.yaml", dir}, {"commit", "--quiet", "-m", "Get ready for load"}, {"push", "--quiet", "origin", "main"},
	} {
		if _, err := l.git(ctx, seed, args...); err != nil {
			return err
		}
	}
	// Start from a main that is known to work.
	first := l.command(ctx, seed, l.trib, "run")
	first.Env = append(first.Env, "LOAD_FLAKY=0")
	if out, err := first.CombinedOutput(); err != nil {
		return fmt.Errorf("trib run: %w\n%s", err, out)
	}
	names := []string{"watcher", "breaker"}
	for i := range l.agents {
		names = append(names, fmt.Sprint("agent-", i+1))
	}
	for _, name := range names {
		if err := l.clone(ctx, name); err != nil {
			return err
		}
	}
	return nil
}

func (l *load) clone(ctx context.Context, name string) error {
	at := filepath.Join(l.tmp, name)
	if _, err := l.git(ctx, l.tmp, "clone", "--quiet", l.remote, at); err != nil {
		return err
	}
	for _, program := range []string{"upload-pack", "receive-pack"} {
		slow := fmt.Sprintf("sleep %g; git-%s", l.latency.Seconds(), program)
		if _, err := l.git(ctx, at, "config", "remote.origin."+strings.ReplaceAll(program, "-", ""), slow); err != nil {
			return err
		}
	}
	return nil
}

// agentsWork has every agent land its branches, and returns those once they have.
func (l *load) agentsWork(ctx context.Context) []*work {
	all := l.plan()
	fmt.Printf("%d agents, %d branches, a check of %s\n", l.agents, len(all), l.check)
	l.start = time.Now()
	var wg sync.WaitGroup
	for i := range l.agents {
		wg.Go(func() {
			sleep(ctx, l.over*time.Duration(i)/time.Duration(l.agents))
			for n := range l.each {
				w := all[n*l.agents+i]
				w.err = l.land(ctx, filepath.Join(l.tmp, fmt.Sprint("agent-", i+1)), w)
			}
		})
	}
	if l.downAfter > 0 {
		wg.Go(func() {
			sleep(ctx, l.downAfter)
			if err := write(l.tmp, "down", ""); err != nil {
				fmt.Println(err)
			}
			sleep(ctx, l.downFor)
			os.Remove(filepath.Join(l.tmp, "down"))
			fmt.Printf("the environment was down until %s after the start\n", time.Since(l.start).Round(time.Second))
		})
	}
	if l.breakAfter > 0 {
		w := &work{name: "fix", kind: fix, at: dir}
		if l.parts > 0 {
			w.at = part(0)
		}
		all = append(all, w)
		wg.Go(func() { w.err = l.breakMain(ctx, w) })
	}
	wg.Wait()
	// Someone or something else may have mended main before the fix was ready.
	return slices.DeleteFunc(all, func(w *work) bool { return errors.Is(w.err, errMended) })
}

var errMended = errors.New("main was mended already")

// plan decides what is wrong with each branch. The same seed gives the same plan.
func (l *load) plan() []*work {
	total := l.agents * l.each
	var all []*work
	add := func(k kind, percentage int) {
		for range (total*percentage + 50) / 100 {
			all = append(all, &work{kind: k})
		}
	}
	add(conflict, l.conflict)
	add(broken, l.broken)
	pairs := len(all)
	add(clash, l.clash)
	for i, w := range all[pairs:] {
		w.pair = fmt.Sprintf("clash-%d-%c", i/2+1, 'a'+i%2)
	}
	all = all[:min(len(all), total)]
	for len(all) < total {
		all = append(all, &work{kind: good})
	}
	random := rand.New(rand.NewSource(l.seed))
	random.Shuffle(total, func(i, j int) { all[i], all[j] = all[j], all[i] })
	pairsAt := map[string]string{}
	for i, w := range all {
		w.name, w.at = fmt.Sprintf("work-%03d", i+1), dir
		if l.parts == 0 {
			continue
		}
		switch n := random.Intn(100); {
		case n < l.common:
			w.at = common
		case n < l.common+l.docs && w.kind != broken && w.kind != clash:
			w.at = docs
		default:
			w.at = part(random.Intn(l.parts))
		}
		if w.pair != "" { // they only clash in the same place
			pair := w.pair[:len(w.pair)-1]
			if at, ok := pairsAt[pair]; ok {
				w.at = at
			}
			pairsAt[pair] = w.at
		}
	}
	return all
}

// land does what an agent does: make a change, hand it over, and if it comes back,
// mend what is wrong with it and hand it over again.
func (l *load) land(ctx context.Context, at string, w *work) error {
	if err := l.gits(ctx, at, []string{"fetch", "--quiet", "origin"}, []string{"switch", "--quiet", "-c", w.name, "origin/main"}); err != nil {
		return err
	}
	files := map[string]string{w.at + "/" + w.name: w.name + "\n"}
	switch w.kind {
	case good: // The ordinary change above is enough.
	case conflict:
		files[dir+"/shared"] = w.name + "\n"
	case broken:
		files[w.at+"/broken-"+w.name] = ""
	case clash:
		files[w.at+"/"+w.pair] = ""
	case fix:
		delete(files, w.at+"/"+w.name)
		if err := os.Remove(filepath.Join(at, w.at, "broken-main")); errors.Is(err, os.ErrNotExist) {
			return errMended
		} else if err != nil {
			return err
		}
	}
	for name, content := range files {
		if err := write(at, name, content); err != nil {
			return err
		}
	}
	message := fmt.Sprintf("Add %s (%s)", w.name, w.kind)
	if _, err := l.git(ctx, at, "add", "--all", dir); err != nil {
		return err
	}
	if l.evidence && (w.kind == good || w.kind == conflict) {
		cmd := l.command(ctx, at, l.trib, "commit", "-m", message)
		cmd.Env = append(cmd.Env, "LOAD_FLAKY=0", "LOAD_LOG="+filepath.Join(l.tmp, "agents-runs"))
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("trib commit: %w\n%s", err, out)
		}
	} else if _, err := l.git(ctx, at, "commit", "--quiet", "-m", message); err != nil {
		return err
	}
	w.asked = time.Now()
	for {
		why, err := l.handOver(ctx, at, w)
		if err != nil {
			return err
		}
		if why == "" {
			w.landed = time.Now()
			w.took = w.landed.Sub(w.asked)
			return nil
		}
		w.back = append(w.back, why)
		mended, err := l.mend(ctx, at, w)
		if err != nil {
			return err
		}
		if !mended {
			w.wrong = append(w.wrong, why)
		}
	}
}

// handOver runs trib land, and returns why the work was handed back if it was.
func (l *load) handOver(ctx context.Context, at string, w *work) (why string, err error) {
	cmd := l.command(ctx, at, l.trib, "land", "-wait", l.stop.String(), "-m", "Add "+w.name)
	out, err := cmd.CombinedOutput()
	if l.verbose {
		for line := range strings.Lines(string(out)) {
			fmt.Printf("%s: %s", w.name, line)
		}
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		for line := range strings.Lines(string(out)) {
			if why, ok := strings.CutPrefix(line, "handed back: "); ok {
				return strings.TrimSpace(why), nil
			}
		}
	}
	if err != nil {
		return "", fmt.Errorf("trib land: %w\n%s", err, out)
	}
	return "", nil
}

// mend brings a branch up to date and takes out what is wrong with it. It returns
// false if nothing was, in which case the branch shouldn't have been handed back.
func (l *load) mend(ctx context.Context, at string, w *work) (mended bool, err error) {
	if _, err := l.git(ctx, at, "merge", "--quiet", "--no-edit", "origin/main"); err != nil {
		if w.kind != conflict {
			return false, err
		}
		theirs, err := l.git(ctx, at, "show", "origin/main:"+dir+"/shared")
		if err != nil {
			return false, err
		}
		if err := write(at, dir+"/shared", theirs+" "+w.name+"\n"); err != nil {
			return false, err
		}
		return true, l.gits(ctx, at, []string{"add", dir}, []string{"commit", "--quiet", "--no-edit"})
	}
	bad := "broken-" + w.name
	if w.kind == clash {
		other := map[byte]string{'a': "b", 'b': "a"}[w.pair[len(w.pair)-1]]
		if _, err := os.Stat(filepath.Join(at, w.at, w.pair[:len(w.pair)-1]+other)); err != nil {
			return false, nil // the other one hasn't landed, so there is no clash yet
		}
		bad = w.pair
	}
	if _, err := os.Stat(filepath.Join(at, w.at, bad)); err != nil {
		return false, nil
	}
	return true, l.gits(ctx, at, []string{"rm", "--quiet", w.at + "/" + bad}, []string{"commit", "--quiet", "-m", "Mend " + w.name})
}

// breakMain pushes a commit that fails the check straight to main, and lands its fix
// some time later.
func (l *load) breakMain(ctx context.Context, w *work) error {
	at := filepath.Join(l.tmp, "breaker")
	sleep(ctx, l.breakAfter)
	for {
		if err := l.gits(ctx, at, []string{"fetch", "--quiet", "origin"}, []string{"reset", "--quiet", "--hard", "origin/main"}); err != nil {
			return err
		}
		// Half of the good ones come before it, and half after.
		for i := range l.beside + 1 {
			name := fmt.Sprint("beside-", i)
			if i == l.beside/2 {
				name = "broken-main"
			}
			if err := write(at, w.at+"/"+name, ""); err != nil {
				return err
			}
			if err := l.gits(ctx, at, []string{"add", dir}, []string{"commit", "--quiet", "-m", "Push " + name}); err != nil {
				return err
			}
		}
		if _, err := l.git(ctx, at, "push", "--quiet", "origin", "main"); err == nil {
			break
		} else if ctx.Err() != nil {
			return err
		}
	}
	l.broke = time.Now()
	fmt.Printf("main broke after %s\n", l.broke.Sub(l.start).Round(time.Second))
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() {
		for ctx.Err() == nil {
			if files, err := l.files(ctx); err == nil && !slices.Contains(files, "broken-main") {
				l.mended = time.Now()
				return
			}
			sleep(ctx, time.Second)
		}
	})
	sleep(ctx, l.fixAfter)
	return l.land(ctx, at, w)
}

// settle waits for the watcher to verify the last of what landed, and to put back what
// it quarantined.
func (l *load) settle(ctx context.Context) {
	for range 60 + int(20*l.check.Seconds()) {
		main, err := l.git(ctx, l.remote, "rev-parse", "main")
		tag, _ := l.git(ctx, l.remote, "rev-parse", "--verify", "--quiet", "confidence/fast")
		if main == tag && len(l.missing(ctx)) == 0 || err != nil {
			return
		}
		sleep(ctx, time.Second)
	}
}

// missing returns the good commits pushed along with the one that broke main that
// main doesn't have.
func (l *load) missing(ctx context.Context) (names []string) {
	if l.broke.IsZero() {
		return nil
	}
	files, _ := l.files(ctx)
	for i := range l.beside + 1 {
		if name := fmt.Sprint("beside-", i); i != l.beside/2 && !slices.Contains(files, name) {
			names = append(names, name)
		}
	}
	return names
}

// files returns the names of the files that main has now, without their directories.
func (l *load) files(ctx context.Context) (names []string, err error) {
	out, err := l.git(ctx, l.remote, "ls-tree", "-r", "--name-only", "main:"+dir)
	for name := range strings.FieldsSeq(out) {
		names = append(names, filepath.Base(name))
	}
	return names, err
}

// report says how it went, and whether trib got everything right.
func (l *load) report(ctx context.Context, all []*work, took time.Duration, runs int) (ok bool, err error) {
	var waits []time.Duration
	var problems []string
	back, wrong := 0, 0
	on, err := l.files(ctx)
	if err != nil {
		return false, err
	}
	for _, w := range all {
		back += len(w.back)
		wrong += len(w.wrong)
		if w.err != nil {
			problems = append(problems, fmt.Sprintf("%s (%s) didn't land: %v", w.name, w.kind, w.err))
			continue
		}
		waits = append(waits, w.took)
		if w.kind != fix && !slices.Contains(on, w.name) {
			problems = append(problems, w.name+" was said to have landed, but isn't on main")
		}
	}
	for _, f := range on {
		if strings.HasPrefix(f, "broken-") || strings.HasPrefix(f, "clash-") && strings.HasSuffix(f, "-a") && slices.Contains(on, strings.TrimSuffix(f, "a")+"b") {
			problems = append(problems, f+" is on main, and breaks it")
		}
	}
	for _, name := range l.missing(ctx) {
		problems = append(problems, name+" was pushed to main, and is gone")
	}
	main, _ := l.git(ctx, l.remote, "rev-parse", "main")
	if tag, _ := l.git(ctx, l.remote, "rev-parse", "--verify", "--quiet", "confidence/fast"); tag != main {
		problems = append(problems, "confidence/fast didn't reach main")
	}

	times := l.command(ctx, filepath.Join(l.tmp, "watcher"), l.trib, "times")
	times.Stdout, times.Stderr = os.Stdout, os.Stderr
	fmt.Println("\ntrib times says:")
	if err := times.Run(); err != nil {
		return false, err
	}

	slices.Sort(waits)
	at := func(percent int) time.Duration { return percentile(waits, percent).Round(time.Millisecond) }
	fmt.Println()
	out := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintf(out, "landed\t%d of %d in %s, %.1f a minute\n", len(waits), len(all), took.Round(time.Second), float64(len(waits))/took.Minutes())
	fmt.Fprintf(out, "waited\tp50 %s, p90 %s, p95 %s, p99 %s, longest %s, mending included\n", at(50), at(90), at(95), at(99), at(100))
	fmt.Fprintf(out, "check runs\t%d, %.2f for each branch\n", runs, float64(runs)/float64(max(1, len(waits))))
	if l.evidence {
		fmt.Fprintf(out, "\t%d more by the agents, before they handed over\n", l.runs("agents-runs"))
	}
	fmt.Fprintf(out, "handed back\t%d times, %d of them for no fault of the work\n", back, wrong)
	if !l.broke.IsZero() {
		if l.mended.IsZero() {
			l.mended = time.Now()
		}
		during := 0
		for _, w := range all {
			if w.kind != fix && w.landed.After(l.broke) && w.landed.Before(l.mended) {
				during++
			}
		}
		fmt.Fprintf(out, "main broken\tfor %s, in which %d landed\n", l.mended.Sub(l.broke).Round(time.Second), during)
	}
	out.Flush()
	slices.SortFunc(all, func(a, b *work) int { return cmp.Compare(a.name, b.name) })
	for _, w := range all {
		for _, why := range w.wrong {
			fmt.Printf("  %s (%s): %s\n", w.name, w.kind, why)
		}
	}
	for _, p := range problems {
		fmt.Println("WRONG:", p)
	}
	return len(problems) == 0, nil
}

// runs counts how often checks have run, by a log of theirs.
func (l *load) runs(log string) int {
	data, _ := os.ReadFile(filepath.Join(l.tmp, log))
	return bytes.Count(data, []byte("\n"))
}

func (l *load) command(ctx context.Context, at, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = at, slices.Clone(l.env)
	cmd.WaitDelay = time.Second
	return cmd
}

func (l *load) git(ctx context.Context, at string, args ...string) (string, error) {
	out, err := l.command(ctx, at, "git", args...).CombinedOutput()
	if err != nil {
		err = fmt.Errorf("git %s: %w\n%s", args[0], err, out)
	}
	return strings.TrimSpace(string(out)), err
}

// gits runs several git commands, until one fails.
func (l *load) gits(ctx context.Context, at string, commands ...[]string) error {
	for _, args := range commands {
		if _, err := l.git(ctx, at, args...); err != nil {
			return err
		}
	}
	return nil
}

func write(at, name, content string) error {
	path := filepath.Join(at, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o644)
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// percentile uses nearest rank on sorted samples for percentages from 1 to 100.
func percentile(sorted []time.Duration, percent int) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	return sorted[(percent*len(sorted)-1)/100]
}
