package main

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// simOptions says what happens in a simulation. Zero values are a quiet one.
type simOptions struct {
	seed                 uint64
	clients, works       int  // how many clients there are, and how much each of them does
	quarantines, reverts bool // what the watcher does about a broken main
	declared             bool // checks say which files they need
	later                bool // there is a second, slower stage
	flaky, net           int  // percentage of checks, and of fetches and pushes, that fail for no reason
	bugs                 int  // percentage of the work that has one
	crashes              int  // how often the watcher stops halfway
	pushes               int  // how often someone pushes to main without asking
	stacks, amends       bool
	vanish               bool // some clients never come back
	outages              int  // how often checks fail on everything for a while
}

// world is one simulation. It runs inside a synctest bubble, whose clock only moves
// when everybody in it is waiting for something. So hours in there take seconds, and
// the same seed leads to the same events.
type world struct {
	simOptions
	t     *testing.T
	ctx   context.Context
	dir   string
	start time.Time
	judge *party

	mu       sync.Mutex
	log      []string
	wrong    []string
	seen     map[string]int // how often things happened, to know what a run covered
	nth      map[string]int
	codes    map[string]code
	answers  map[string]answer
	indexes  map[string]string // what was read into each index
	moves    []move
	extra    []*work // pushed right before the watcher did, and nobody's yet
	busy     atomic.Int32
	racing   int
	sorting  bool // a quarantine is open
	stopped  bool // the line is
	outage   []outage
	returned map[string]Verdict // work that was handed back
	out      map[string]stays   // commits that stay in quarantine
}

// stays is why a commit stays in quarantine, and what main was when trib decided that.
type stays struct{ why, main string }

// move is a push that changed a ref that everybody shares.
type move struct {
	by, kind, ref, commit string
}

// outage is a time during which the environment makes checks fail.
type outage struct{ from, to time.Duration }

func (w *world) down() bool {
	now := time.Since(w.start)
	return slices.ContainsFunc(w.outage, func(o outage) bool { return o.from <= now && now < o.to })
}

// party is somebody with a clone. All of its git commands go through run.
type party struct {
	*world
	name    string
	repo    Repo
	fetched string // what the refs were after the last fetch, there and here
	// The rest is for the watcher. It dies at a push of the kind in dieAt.
	dead   atomic.Bool
	die    func()
	dieAt  string
	before bool // the push doesn't get out any more
}

// parties are all of those that are alive now, by the directory of their clone.
var parties sync.Map

var (
	errNet  = errors.New("the network is down")
	errDead = errors.New("this process is dead")
)

func init() {
	others := runGit
	runGit = func(cmd *exec.Cmd) error {
		if p, ok := parties.Load(cmd.Dir); ok {
			return p.(*party).run(cmd)
		}
		return others(cmd)
	}
}

// run runs a git command, unless something gets in the way.
func (p *party) run(cmd *exec.Cmd) error {
	if p.dead.Load() {
		return errDead
	}
	onTime(cmd)
	push := cmd.Args[1] == "push"
	if !push && cmd.Args[1] != "fetch" {
		return p.recall(cmd)
	}
	p.count("fetches and pushes")
	var commit, ref string
	if push {
		commit, ref, _ = strings.Cut(cmd.Args[len(cmd.Args)-1], ":")
	}
	fault := pick(p.seed, p.name, ref, time.Now().UnixNano()) % 1000
	if p != p.judge && fault < uint64(p.net*10) {
		p.count("network faults")
		if push && fault%3 == 0 && cmd.Run() == nil { // it got there, but nobody heard
			p.moved(p.kind(ref, commit), ref, commit)
		}
		return errNet
	}
	if !push {
		return p.fetch(cmd)
	}
	kind := p.kind(ref, commit)
	if kind == "main" && p.name == "watcher" && p.racing > 0 && fault%4 == 0 {
		p.race()
	}
	dies := p.dieAt != "" && (kind == p.dieAt || p.dieAt == "main" && strings.HasPrefix(ref, "refs/heads/"))
	if dies && p.before {
		p.kill(kind + ", before its push")
		return errDead
	}
	err := cmd.Run()
	if err == nil {
		p.moved(kind, ref, commit)
		if kind == "queue" {
			p.look(commit)
		}
	}
	if dies {
		p.kill(kind + ", after its push")
		return errDead
	}
	return err
}

// fetch runs git fetch, unless nothing has changed on either side since the last one.
func (p *party) fetch(cmd *exec.Cmd) error {
	remote := fmt.Sprint(readRefs(filepath.Join(p.dir, "remote.git")))
	here := filepath.Join(p.repo.Dir, ".git")
	if p.fetched != "" && p.fetched == remote+fmt.Sprint(readRefs(here)) {
		return nil
	}
	err := cmd.Run()
	if err == nil {
		p.fetched = remote + fmt.Sprint(readRefs(here))
	}
	return err
}

// answer is what a git command said.
type answer struct {
	stdout, stderr []byte
	err            error
}

// recall runs a git command, or repeats what it said before if it can only say the same
// again. Starting git is nearly all that a simulation costs, and trib often asks the
// same thing.
func (p *party) recall(cmd *exec.Cmd) error {
	about := ""
	switch cmd.Args[1] {
	case "for-each-ref", "rev-list", "log", "cat-file", "merge-base", "ls-files":
		about = p.about(cmd)
	case "rev-parse":
		if cmd.Args[2] == "--verify" { // or it may be about where the clone is
			about = p.about(cmd)
		}
	case "read-tree":
		p.mu.Lock()
		p.indexes[variable(cmd, "GIT_INDEX_FILE")] = cmd.Args[2]
		p.mu.Unlock()
	}
	if about == "" {
		return cmd.Run()
	}
	input, err := io.ReadAll(cmd.Stdin)
	if err != nil {
		return err
	}
	key := strings.Join(cmd.Args[1:], "\x00") + "\x00" + about + "\x00" + string(input)
	p.mu.Lock()
	a, ok := p.answers[key]
	p.mu.Unlock()
	if !ok {
		stdout, stderr := cmd.Stdout, cmd.Stderr
		var said, complained bytes.Buffer
		cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(input), &said, &complained
		a.err = cmd.Run()
		a.stdout, a.stderr = said.Bytes(), complained.Bytes()
		cmd.Stdout, cmd.Stderr = stdout, stderr
		// If it complained, that may be about a commit that still has to arrive.
		if a.err == nil || exitCode(a.err) == 1 && len(a.stderr) == 0 {
			p.mu.Lock()
			p.answers[key] = a
			p.mu.Unlock()
		}
	}
	cmd.Stdout.Write(a.stdout)
	cmd.Stderr.Write(a.stderr)
	return a.err
}

var commitHash = regexp.MustCompile(`^[0-9a-f]{40}$`)

// about returns everything that the answer to a git command depends on besides the
// command itself, or nothing if that can't be told. Commits never change, so that is
// what the refs it names hold.
func (p *party) about(cmd *exec.Cmd) string {
	if cmd.Args[1] == "ls-files" {
		p.mu.Lock()
		defer p.mu.Unlock()
		return p.indexes[variable(cmd, "GIT_INDEX_FILE")]
	}
	refs := readRefs(filepath.Join(p.repo.Dir, ".git"))
	var all strings.Builder
	all.WriteString("refs")
	for _, arg := range cmd.Args[2:] {
		if strings.HasPrefix(arg, "-") {
			continue
		}
		if cmd.Args[1] == "for-each-ref" {
			for _, name := range slices.Sorted(maps.Keys(refs)) {
				if strings.HasPrefix(name, arg) {
					fmt.Fprintf(&all, " %s %s", name, refs[name])
				}
			}
			continue
		}
		for name := range strings.SplitSeq(arg, "..") {
			name, _, _ = strings.Cut(name, ":")
			name, _, _ = strings.Cut(name, "^")
			if strings.HasSuffix(name, "HEAD") {
				return "" // that isn't among the refs
			}
			for _, full := range []string{name, "refs/remotes/" + name, "refs/tags/" + name, "refs/heads/" + name} {
				if at, ok := refs[full]; ok {
					fmt.Fprintf(&all, " %s %s", full, at)
					break
				}
			}
		}
	}
	return all.String()
}

func variable(cmd *exec.Cmd, name string) (value string) {
	for _, kv := range cmd.Env {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			value = v
		}
	}
	return value
}

// readRefs returns what a repository's refs hold.
func readRefs(dir string) map[string]string {
	refs := map[string]string{}
	packed, _ := os.ReadFile(filepath.Join(dir, "packed-refs"))
	for line := range strings.Lines(string(packed)) {
		if commit, name, ok := strings.Cut(strings.TrimSpace(line), " "); ok && commitHash.MatchString(commit) {
			refs[name] = commit
		}
	}
	filepath.WalkDir(filepath.Join(dir, "refs"), func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			data, _ := os.ReadFile(path)
			name, _ := filepath.Rel(dir, path)
			refs[name] = strings.TrimSpace(string(data))
		}
		return nil
	})
	return refs
}

// onTime tells git what time it is, because it can't know this clock.
func onTime(cmd *exec.Cmd) {
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	now := fmt.Sprintf("@%d +0000", time.Now().Unix())
	cmd.Env = append(cmd.Env, "GIT_COMMITTER_DATE="+now, "GIT_AUTHOR_DATE="+now)
}

// kind says what a push is for.
func (p *party) kind(ref, commit string) string {
	switch {
	case ref == "refs/heads/main" && p.name == "watcher":
		message := p.message(commit)
		switch {
		case strings.Contains(message, "\n"+quarantineTrailer+": "):
			p.count("quarantines")
			return "quarantine"
		case strings.Contains(message, "\n"+backTrailer+": "):
			p.count("put back")
			return "put back"
		case strings.Contains(message, "\n"+revertTrailer+": "):
			p.count("reverts")
			return "revert"
		}
		return "main"
	case strings.HasPrefix(ref, "refs/tags/"):
		return "tag"
	case strings.HasPrefix(ref, queueRefs):
		return "queue"
	}
	return ref
}

func (p *party) message(commit string) string {
	cmd := exec.Command("git", "log", "-1", "--format=%B", commit)
	cmd.Dir = p.repo.Dir
	out, err := cmd.Output()
	if err != nil {
		p.fail("reading the message of %s: %v", commit, err)
	}
	return string(out)
}

func (p *party) kill(when string) {
	p.count("crashes at " + strings.Split(when, ",")[0])
	p.say(p.name, "dies at "+when)
	p.dead.Store(true)
	p.dieAt = ""
	p.die()
}

func (p *party) moved(kind, ref, commit string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.moves = append(p.moves, move{p.name, kind, ref, commit})
	if kind == "quarantine" {
		if p.sorting {
			p.seen["quarantines while one was open"]++
		}
		p.sorting = true
	}
}

// look takes in what the watcher says.
func (p *party) look(commit string) {
	cmd := exec.Command("git", "cat-file", "blob", commit+":"+reportFile)
	cmd.Dir = p.repo.Dir
	out, err := cmd.Output()
	var rep QueueReport
	if err == nil {
		err = json.Unmarshal(out, &rep)
	}
	if err != nil {
		p.fail("reading the queue: %v", err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, v := range rep.Returned {
		p.returned[v.Request] = v
	}
	if stopped := rep.Stopped != nil; stopped != p.stopped {
		if p.stopped = stopped; stopped {
			p.seen["stops"]++
		}
	}
	if rep.Quarantine == nil || rep.Quarantine.open() || !p.sorting {
		return
	}
	main := ""
	for _, m := range p.moves {
		if m.ref == "refs/heads/main" {
			main = m.commit
		}
	}
	culprits := 0
	for _, o := range rep.Quarantine.Out {
		p.out[o.Commit] = stays{o.Why, main}
		if strings.HasPrefix(o.Why, "broke ") {
			culprits++
		}
	}
	p.sorting = false
	if culprits > 1 {
		p.seen["quarantines with several culprits"]++
	}
}

func (w *world) say(who, what string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for line := range strings.Lines(what) {
		w.log = append(w.log, fmt.Sprintf("%9s %-10s %s", time.Since(w.start).Round(time.Second/10), who, strings.TrimRight(line, "\n")))
		if *simSeed != 0 {
			fmt.Println(w.log[len(w.log)-1])
		}
	}
}

// voice is where a trib prints.
type voice struct {
	*world
	who string
	all bytes.Buffer
}

func (v *voice) Write(p []byte) (int, error) {
	v.all.Write(p)
	v.say(v.who, string(p))
	return len(p), nil
}

// fail notes that trib got something wrong.
func (w *world) fail(format string, args ...any) {
	what := fmt.Sprintf(format, args...)
	w.say("WRONG", what)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.wrong = append(w.wrong, what)
}

func (w *world) count(what string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.seen[what]++
}

// chance is true for a percentage of the things that are asked about.
func (w *world) chance(percentage int, about ...any) bool {
	return pick(append([]any{w.seed, " "}, about...)...)%100 < uint64(percentage)
}

// sleep waits, and reports whether the simulation still goes on after that. No two
// parties wake up in the same instant, so that their order doesn't depend on luck.
func (w *world) sleep(d time.Duration, who string) bool {
	d += time.Duration(pick(w.seed, who, time.Now().UnixNano()) % uint64(time.Second))
	select {
	case <-w.ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// join gives somebody a clone.
func (w *world) join(name string) *party {
	p := &party{world: w, name: name, repo: Repo{filepath.Join(w.dir, name)}}
	w.setUp(w.dir, "clone", "--quiet", "remote.git", name)
	parties.Store(p.repo.Dir, p)
	return p
}

// setUp runs git without anything getting in the way.
func (w *world) setUp(dir string, args ...string) string {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	onTime(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		w.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// read returns the code in a commit.
func (p *party) read(commit string) code {
	p.mu.Lock()
	c := p.codes[commit]
	p.mu.Unlock()
	if c != nil {
		return c
	}
	cmd := exec.Command("git", "archive", "--format=tar", commit)
	cmd.Dir = p.repo.Dir
	out, err := cmd.Output()
	if err != nil {
		p.fail("reading %s: %v", commit, err)
		return code{}
	}
	c = code{}
	for in := tar.NewReader(bytes.NewReader(out)); ; {
		h, err := in.Next()
		if err != nil {
			break
		}
		if h.Typeflag == tar.TypeReg && h.Name != configFile {
			data, _ := io.ReadAll(in)
			c[h.Name] = strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
		}
	}
	if len(commit) == 40 { // and not the name of something that moves
		p.mu.Lock()
		p.codes[commit] = c
		p.mu.Unlock()
	}
	return c
}

// simBackend answers for checks without running anything. Time is all they take.
type simBackend struct{ *party }

func (b simBackend) Run(ctx context.Context, job Job, out io.Writer) (res Result, err error) {
	for try := 0; ; try++ {
		b.mu.Lock()
		key := job.Check + " " + job.Commit
		b.nth[key]++
		n := b.nth[key]
		b.mu.Unlock()
		took := 5*time.Second + time.Duration(pick(b.seed, key, n)%uint64(40*time.Second))
		select {
		case <-ctx.Done():
			return res, ctx.Err()
		case <-time.After(took):
		}
		b.count("check runs")
		res.Run += took
		why := b.read(job.Commit).fails(job.Check)
		if why == "" && b.down() {
			b.count("failures in an outage")
			why = "the service it needs is down"
		}
		if why == "" && b.chance(b.flaky, "flaky", key, n) {
			b.count("flaky failures")
			why = "failed for no reason"
		}
		if res.Passed = why == ""; res.Passed {
			res.Twice = false
			return res, nil
		}
		fmt.Fprintln(out, why)
		if !job.Keep || job.Once || try > 0 {
			res.Twice = try > 0
			return res, nil
		}
	}
}

func (w *world) config() string {
	checks, names := "  all: sim all\n", "all"
	if w.declared {
		checks, names = "", "a, b"
		for _, part := range []string{"a", "b"} {
			checks += fmt.Sprintf("  %s: {run: sim %s, files: [src/common, src/%s]}\n", part, part, part)
		}
	}
	stages := "  - {name: fast, checks: [" + names + "]}\n"
	if w.later {
		checks += "  deep: sim deep\n"
		stages += "  - {name: slow, checks: [deep]}\n"
	}
	return "checks:\n" + checks + "stages:\n" + stages
}

func (w *world) stages() map[string][]string {
	stages := map[string][]string{"fast": {"all"}}
	if w.later {
		stages["slow"] = []string{"all", "deep"}
	}
	return stages
}

// write makes the files in a directory those of the code.
func (c code) write(dir string) error {
	now, err := readCode(dir)
	if err != nil {
		return err
	}
	for file := range now {
		if c[file] == nil {
			if err := os.Remove(filepath.Join(dir, file)); err != nil {
				return err
			}
		}
	}
	for file, lines := range c {
		if slices.Equal(now[file], lines) {
			continue
		}
		at := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(at, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// readCode reads the code in a directory.
func readCode(dir string) (code, error) {
	c := code{}
	for _, top := range []string{"src", "docs"} {
		err := filepath.WalkDir(filepath.Join(dir, top), func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				if errors.Is(err, os.ErrNotExist) {
					return nil
				}
				return err
			}
			data, err := os.ReadFile(path)
			name, _ := filepath.Rel(dir, path)
			c[name] = strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return c, nil
}

// watch keeps a watcher running until the simulation is over. It stops now and then,
// sometimes in the worst moment, and comes back a while later.
func (w *world) watch() {
	kinds := []string{"", "main", "tag", "queue", "quarantine", "put back", "revert", "after quarantine"}
	var p *party
	for n := 0; w.ctx.Err() == nil; n++ {
		if p == nil || w.chance(50, "new clone", n) { // as after a deploy
			if p != nil {
				os.RemoveAll(p.repo.Dir)
			}
			p = w.join("watcher")
		} else {
			p = &party{world: w, name: "watcher", repo: p.repo}
			parties.Store(p.repo.Dir, p)
		}
		ctx, cancel := context.WithCancel(w.ctx)
		p.die = cancel
		if n < w.crashes {
			after := 30*time.Second + time.Duration(pick(w.seed, "crash", n)%uint64(10*time.Minute))
			kind, before := kinds[pick(w.seed, "kind", n)%uint64(len(kinds))], w.chance(50, "before", n)
			go func() {
				select {
				case <-ctx.Done():
					return
				case <-time.After(after):
				}
				switch {
				case kind == "" && before:
					w.count("clean stops")
					w.say(p.name, "is stopped")
					cancel()
				case kind == "":
					p.kill("nothing special")
				case kind == "after quarantine":
					p.awaitQuarantine(ctx)
					if w.sleep(time.Duration(pick(w.seed, "into", n)%uint64(90*time.Second)), "killer") && ctx.Err() == nil {
						p.kill("sorting a quarantine")
					}
				default:
					p.before, p.dieAt = before, kind
				}
			}()
		}
		t := newTrib(p.repo, simBackend{p}, &voice{world: w, who: "watcher"})
		t.quarantines, t.reverts, t.cleanEvery = w.quarantines, w.reverts, 20*time.Minute
		w.say("watcher", "starts")
		w.mu.Lock()
		if w.sorting {
			w.seen["restarts while a quarantine was open"]++
		}
		w.mu.Unlock()
		if err := t.Watch(ctx, "main", "", 15*time.Second, true); err != nil {
			w.fail("trib watch stopped by itself: %v", err)
		}
		cancel()
		if !w.sleep(time.Duration(pick(w.seed, "down", n)%uint64(3*time.Minute)), "watcher") {
			return
		}
	}
}

// awaitQuarantine waits for the watcher to set something aside.
func (p *party) awaitQuarantine(ctx context.Context) {
	p.mu.Lock()
	from := len(p.moves)
	p.mu.Unlock()
	for ctx.Err() == nil {
		p.mu.Lock()
		open := slices.ContainsFunc(p.moves[from:], func(m move) bool { return m.kind == "quarantine" })
		p.mu.Unlock()
		if open {
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

// queue returns what the watcher last said about the work waiting to land.
func (p *party) queue() (rep QueueReport) {
	if err := p.repo.readReport(queueRefs+"main", &rep); err != nil {
		p.fail("reading the queue: %v", err)
	}
	return rep
}
