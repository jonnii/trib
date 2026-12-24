package engine

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

// WorkPasswordVariable is the environment variable holding what workers and trib watch
// know each other by. Checks don't get to see it.
const WorkPasswordVariable = "TRIB_WORK_PASSWORD"

const (
	// NextPath is where a worker asks for a job, and waits until there is one.
	NextPath = "/work/next"
	// JobPath and a job's id is where a worker says how it goes, for as long as it takes.
	JobPath = "/work/job/"
	// GitPath is where a worker fetches commits, with git.
	GitPath = "/work/git"
)

// Other is how a worker says that it takes every kind of work that it doesn't name.
const Other = "other"

const (
	workQuiet  = 30 * time.Second // how long a worker can say nothing before its job goes to another
	workBeat   = 3 * time.Second  // how often it says that it is still there
	workCall   = 10 * time.Second // how long it says how a job goes in one call, well below workQuiet
	nextWait   = 25 * time.Second // how long it waits for a job before it asks again
	mostLosses = 2                // how many workers a job may take down with it
	mostErrors = 2                // how many times workers may fail to run it
)

// Pool is a backend that hands jobs to workers on other machines. They connect to it, so
// it doesn't have to know where they are or how many there will be. They get the commits from
// it too, so they need no access to the remote, and what they check doesn't have to be there.
type Pool struct {
	repo     Repo
	out      io.Writer
	password string
	quiet    time.Duration
	patience time.Duration         // how long a job gives way to what has to pass to land
	scale    func(context.Context) // starts and stops workers, if something can

	mu      sync.Mutex
	waiting []*task // in the order they came
	running map[string]*task
	workers map[string]*poolWorker
	since   map[string]string // when what earlier runs of a check left was last given up, by check
	warm    map[string]string // the worker that last ran a check
	news    chan struct{}     // has something when status says something else than before
	wanted  *int              // how many workers there should be, if that changes
}

// task is a job that somebody waits for.
type task struct {
	job    Job
	ctx    context.Context
	ended  chan outcome
	came   time.Time
	queued time.Time     // the last time
	given  time.Time     // to its worker
	took   time.Duration // to find a worker

	id     string // of this attempt
	worker *poolWorker
	lane   string // what it counts as there
	silent *time.Timer
	stop   func() // makes the worker give up on it, once that has said something about it
	errs   int
	lost   map[string]time.Time // the workers that went away with it, and when
}

type outcome struct {
	res    Result
	output []byte
	err    error
}

// poolWorker is a worker as the pool sees it. The pool counts what runs there, so that a job
// that ends makes room at once.
type poolWorker struct {
	Offer
	seen    time.Time // when it last asked for a job or said something about one
	busy    int
	running map[string]int
	asks    chan *task // where it waits for a job, or nil
	closing bool       // it only finishes what it has
}

// Offer is what a worker says that it can do.
type Offer struct {
	Name string         `json:"name"`
	Take map[string]int `json:"take"` // how many jobs at once, by kind
	Most int            `json:"most"` // and in all
}

// lane returns what a kind of job counts as on a worker, and whether it takes them at all.
func (o Offer) lane(kind string) (string, bool) {
	if o.Take[kind] > 0 {
		return kind, true
	}
	return Other, o.Take[Other] > 0
}

func (w *poolWorker) room(kind string) bool {
	lane, ok := w.lane(kind)
	return ok && w.busy < w.Most && w.running[lane] < w.Take[lane]
}

// SentJob is a job on its way to a worker.
type SentJob struct {
	ID     string `json:"id"`
	Since  string `json:"since,omitempty"`
	Doubts bool   `json:"doubts,omitempty"`
	Calls  bool   `json:"calls,omitempty"` // the worker can say how it goes in several calls
	Job    Job    `json:"job"`
}

// JobNews is a line of what a worker says about a job. One without anything only means that
// it is still there.
type JobNews struct {
	Doubt  []byte        `json:"doubt,omitempty"` // it failed, and runs again from nothing
	Took   time.Duration `json:"took,omitempty"`
	Result *Result       `json:"result,omitempty"`
	Output []byte        `json:"output,omitempty"`
	Error  string        `json:"error,omitempty"` // it couldn't be run
	Leaves bool          `json:"leaves,omitempty"`
	// Closing says that the worker takes no more jobs. This one goes on.
	Closing bool `json:"closing,omitempty"`
	// More ends this call. The rest comes in another one.
	More bool `json:"more,omitempty"`
}

func newPool(repo Repo, password string, out io.Writer) *Pool {
	return &Pool{repo: repo, password: password, out: out, quiet: workQuiet, patience: maxBehind,
		running: map[string]*task{}, workers: map[string]*poolWorker{}, since: map[string]string{},
		warm: map[string]string{}, news: make(chan struct{}, 1)}
}

// Workers has checks run on workers that connect to addr, instead of on this machine.
func (t *Trib) Workers(addr, password string) error {
	if len(password) < shortestWorkPassword {
		return fmt.Errorf("%s needs at least %d characters", WorkPasswordVariable, shortestWorkPassword)
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	pool := newPool(t.repo, password, t.out)
	t.backend = pool
	fmt.Fprintf(t.out, "waiting for workers on %s\n", listener.Addr())
	go func() {
		server := &http.Server{Handler: pool, ReadHeaderTimeout: 10 * time.Second}
		fmt.Fprintf(t.out, "can't hear workers any more: %v\n", server.Serve(listener))
	}()
	return nil
}

const shortestWorkPassword = 20

// Run waits until a worker has an answer. If a worker goes away, another one gets the job.
func (p *Pool) Run(ctx context.Context, job Job, out io.Writer) (res Result, err error) {
	return p.runQueued(ctx, job, out, nil)
}

func (p *Pool) runQueued(ctx context.Context, job Job, out io.Writer, queued chan<- struct{}) (res Result, err error) {
	t := &task{job: job, ctx: ctx, ended: make(chan outcome, 1), came: time.Now(), queued: time.Now()}
	p.mu.Lock()
	if job.Forget {
		p.since[job.Check] = time.Now().Format(time.RFC3339Nano)
	}
	p.put(t)
	p.mu.Unlock()
	if queued != nil {
		close(queued)
	}
	notice := time.NewTimer(p.quiet)
	defer notice.Stop()
	patience := time.NewTimer(p.patience)
	defer patience.Stop()
	for {
		select {
		case o := <-t.ended:
			o.res.Queue += t.took
			if o.err == nil {
				_, o.err = out.Write(o.output)
			}
			return o.res, o.err
		case <-patience.C:
			p.mu.Lock()
			if t.level() > 0 {
				for _, w := range p.workers {
					p.offer(w) // it can run next to others now
				}
			}
			p.mu.Unlock()
		case <-notice.C:
			if p.unserved(t) {
				fmt.Fprintf(p.out, "%s waits, because no worker takes %s\n", job.Check, job.Kind)
			}
		case <-ctx.Done():
			p.mu.Lock()
			defer p.mu.Unlock()
			p.free(t)
			p.waiting = slices.DeleteFunc(p.waiting, func(o *task) bool { return o == t })
			return res, ctx.Err()
		}
	}
}

// unserved says whether a job waits for a kind of worker that there isn't.
func (p *Pool) unserved(t *task) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return t.worker == nil && !p.served(t.job.Kind)
}

func (p *Pool) served(kind string) bool {
	for _, w := range p.workers {
		if _, ok := w.lane(kind); ok && p.open(w) {
			return true
		}
	}
	return false
}

func (p *Pool) here(w *poolWorker) bool {
	return w.asks != nil || w.busy > 0 || time.Since(w.seen) < p.quiet
}

// open says whether a worker is there and takes more jobs, now or later.
func (p *Pool) open(w *poolWorker) bool { return !w.closing && p.here(w) }

// The functions from here to free need the lock.

// first says whether a job has to pass for work to land.
func (t *task) first() bool { return t.job.Rank == 0 && !t.job.Aside && !t.job.Behind }

// level says how long a job can wait: 0 for what has to pass to land and what looks at an
// environment, 1 for the other checks of later stages, 2 for background work, and 3 for a disposable preview.
func (t *task) level() int {
	if t.job.speculative {
		return 3
	}
	switch {
	case t.job.Aside:
		return 2
	case t.job.Behind:
		return 1
	}
	return 0
}

// yields says whether a job still gives way to those of a lower level. It stops doing that at
// some point, or a busy queue would keep commits from ever passing its stage.
func (p *Pool) yields(t *task) bool {
	return t.job.speculative || t.level() > 0 && time.Since(t.came) < p.patience
}

// on returns the jobs of a worker that are like that.
func (p *Pool) on(w *poolWorker, like func(*task) bool) (found []*task) {
	for _, t := range p.running {
		if t.worker == w && like(t) {
			found = append(found, t)
		}
	}
	return found
}

// fits says whether a worker can take a job now. A slow check would hold up landing on the
// same machine, so they don't share one, unless the slow one has waited for long enough.
func (p *Pool) fits(t *task, w *poolWorker) bool {
	switch {
	case w.asks == nil || !w.room(t.job.Kind), t.job.speculative && (w.busy > 0 || w.closing):
		return false
	case p.yields(t):
		return len(p.on(w, (*task).first)) == 0
	case t.first():
		return len(p.on(w, p.yields)) == 0
	}
	return true
}

// clear stops jobs that give way to one that found no room, on the worker where that takes
// the fewest and the least urgent ones.
func (p *Pool) clear(t *task) {
	var stops []*task
	cost := func(jobs []*task) (sum int) {
		for _, o := range jobs {
			sum += 3 - o.level()
		}
		return sum
	}
	for _, w := range p.workers {
		if _, ok := w.lane(t.job.Kind); !ok || !p.open(w) {
			continue
		}
		here := p.on(w, func(o *task) bool { return p.yields(o) && o.level() > t.level() })
		if t.first() {
			if len(here) == 0 {
				return // this one will have room soon, without stopping anything
			}
		} else {
			if w.room(t.job.Kind) {
				return // it is only about to ask
			}
			// One is enough, if that makes room.
			lane, _ := w.lane(t.job.Kind)
			here = slices.DeleteFunc(here, func(o *task) bool {
				return w.busy > w.Most || w.running[lane] >= w.Take[lane] && o.lane != lane
			})
			if len(here) == 0 {
				continue
			}
			here = []*task{slices.MaxFunc(here, func(a, b *task) int { return cmp.Compare(a.level(), b.level()) })}
		}
		if stops == nil || cost(here) < cost(stops) {
			stops = here
		}
	}
	for _, o := range stops {
		if o.stop != nil {
			o.stop()
		}
		p.free(o)
	}
	for _, o := range stops {
		o.queued = time.Now()
		if o.job.Turn != nil {
			o.job.Turn(false)
		}
		p.put(o)
	}
}

// tell lets whoever reports the status know that it changed.
func (p *Pool) tell() {
	select {
	case p.news <- struct{}{}:
	default:
	}
}

// put gives a job to a worker that waits for one, or else keeps it until one has room.
func (p *Pool) put(t *task) {
	var best *poolWorker
	for _, w := range p.workers {
		if !p.fits(t, w) {
			continue
		}
		// The emptiest is best, and among those the one that ran it last, for what that left.
		if best == nil || w.busy < best.busy || w.busy == best.busy && w.Name == p.warm[t.job.Check] {
			best = w
		}
	}
	if t.job.speculative && (best == nil || len(p.waiting) > 0 || !t.given.IsZero()) {
		// Never queue, displace a real job, or restart a preempted preview.
		t.ended <- outcome{err: context.Canceled}
		return
	}
	if best == nil {
		p.waiting = append(p.waiting, t)
		p.tell()
		p.clear(t)
		return
	}
	p.give(t, best)
}

// offer finds a job for a worker that waits for one.
func (p *Pool) offer(w *poolWorker) {
	if w.asks == nil {
		return
	}
	at := -1
	for i, t := range p.waiting {
		if p.fits(t, w) && (at < 0 || before(t.job, p.waiting[at].job)) {
			at = i
		}
	}
	if at >= 0 {
		t := p.waiting[at]
		p.waiting = slices.Delete(p.waiting, at, at+1)
		p.give(t, w)
	}
}

// before says whether a job goes first. What somebody waits for does, and then what belongs
// to an earlier stage.
func before(a, b Job) bool {
	if a.Aside != b.Aside {
		return b.Aside
	}
	if a.Rank != b.Rank {
		return a.Rank < b.Rank
	}
	if a.beside != b.beside {
		return b.beside
	}
	return a.typical > b.typical
}

func (p *Pool) give(t *task, w *poolWorker) {
	t.id, t.worker, t.stop, t.given = rand.Text(), w, nil, time.Now()
	p.tell()
	if t.job.Turn != nil {
		t.job.Turn(true)
	}
	t.took += time.Since(t.queued)
	t.lane, _ = w.lane(t.job.Kind)
	w.busy++
	w.running[t.lane]++
	p.running[t.id] = t
	p.warm[t.job.Check] = w.Name
	w.asks <- t
	w.asks = nil
	// If the worker never got it, that isn't the job's fault.
	id := t.id
	t.silent = time.AfterFunc(p.quiet, func() { p.lose(t, id, false, "never started") })
}

// free takes a job away from the worker that has it.
func (p *Pool) free(t *task) {
	if t.worker == nil {
		return
	}
	w := t.worker
	t.silent.Stop()
	p.tell()
	delete(p.running, t.id)
	w.busy--
	w.running[t.lane]--
	t.worker, t.id = nil, ""
	p.offer(w)
}

// lose puts a job back after its worker went away, unless it did that too often. Workers that
// were heard of again don't count, because then it was only the connection.
func (p *Pool) lose(t *task, id string, blame bool, why string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if t.id != id || t.ctx.Err() != nil {
		return
	}
	name := t.worker.Name
	fmt.Fprintf(p.out, "  lost  %-12s on %s, %s\n", t.job.Check, name, why)
	p.free(t)
	gone := 0
	if blame {
		if t.lost == nil {
			t.lost = map[string]time.Time{}
		}
		t.lost[name] = time.Now()
		for name, at := range t.lost {
			if w := p.workers[name]; w == nil || !w.seen.After(at) {
				gone++
			}
		}
	}
	if gone >= mostLosses {
		t.ended <- outcome{output: fmt.Appendf(nil, "%d workers went away while they ran this, so it may be what stops them, for example by using all memory\n", gone),
			res: Result{Note: "its workers went away"}}
		return
	}
	t.queued = time.Now()
	if t.job.Turn != nil {
		t.job.Turn(false)
	}
	p.put(t)
}

func (p *Pool) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_, password, _ := r.BasicAuth()
	if subtle.ConstantTimeCompare([]byte(password), []byte(p.password)) != 1 {
		http.Error(w, "wrong password", http.StatusUnauthorized)
		return
	}
	id, isJob := strings.CutPrefix(r.URL.Path, JobPath)
	switch {
	case strings.HasPrefix(r.URL.Path, GitPath+"/"):
		p.serve(w, r)
	case r.Method != http.MethodPost:
		http.Error(w, "only POST", http.StatusMethodNotAllowed)
	case r.URL.Path == NextPath:
		p.next(w, r)
	case isJob:
		p.follow(w, r, id)
	default:
		http.NotFound(w, r)
	}
}

// next answers a worker that asks for a job.
func (p *Pool) next(w http.ResponseWriter, r *http.Request) {
	var offer Offer
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&offer); err != nil || offer.Name == "" || offer.Most < 1 {
		http.Error(w, "that isn't an offer to work", http.StatusBadRequest)
		return
	}
	asks := make(chan *task, 1)
	p.mu.Lock()
	for name, old := range p.workers {
		if !p.here(old) && name != offer.Name {
			delete(p.workers, name)
		}
	}
	worker := p.workers[offer.Name]
	if worker == nil {
		worker = &poolWorker{running: map[string]int{}}
		p.workers[offer.Name] = worker
		p.tell()
		fmt.Fprintf(p.out, "worker %s takes %s\n", offer.Name, offer)
	}
	worker.Offer, worker.seen, worker.asks = offer, time.Now(), asks
	p.offer(worker)
	p.mu.Unlock()

	var t *task
	select {
	case t = <-asks:
	case <-r.Context().Done():
	case <-time.After(nextWait):
	}
	p.mu.Lock()
	if worker.asks == asks {
		worker.asks = nil
	}
	if t == nil {
		select {
		case t = <-asks: // it came just now
		default:
		}
	}
	if t == nil || t.id == "" {
		p.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	sent := SentJob{ID: t.id, Since: p.since[t.job.Check], Doubts: t.job.Doubt != nil, Calls: true, Job: t.job}
	p.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(sent) // if this fails, the job is missed soon
}

// follow hears how a job goes. The answer only comes at the end, or as soon as nobody wants
// to know any more.
func (p *Pool) follow(w http.ResponseWriter, r *http.Request, id string) {
	p.mu.Lock()
	t := p.running[id]
	if t == nil || !t.silent.Stop() {
		p.mu.Unlock()
		http.Error(w, "nobody waits for that", http.StatusGone)
		return
	}
	attempt, stop := context.WithCancel(t.ctx)
	defer stop()
	t.stop = stop
	p.mu.Unlock()
	control := http.NewResponseController(w)
	defer context.AfterFunc(attempt, func() { control.SetReadDeadline(time.Now()) })()
	lines := json.NewDecoder(r.Body)
	for {
		control.SetReadDeadline(time.Now().Add(p.quiet))
		if attempt.Err() != nil {
			http.Error(w, "nobody waits for that any more", http.StatusGone)
			return
		}
		var news JobNews
		if err := lines.Decode(&news); err != nil {
			why := "it hung up"
			var slow net.Error
			if errors.As(err, &slow) && slow.Timeout() {
				why = "it went quiet"
			}
			p.lose(t, id, true, why)
			http.Error(w, "nobody waits for that any more", http.StatusGone)
			return
		}
		p.mu.Lock()
		if t.id == id {
			t.worker.seen = time.Now()
			if news.Closing && !t.worker.closing {
				t.worker.closing = true
				p.tell()
			}
		}
		p.mu.Unlock()
		switch {
		case news.Doubt != nil && t.job.Doubt != nil:
			t.job.Doubt(news.Doubt, news.Took)
		case news.More:
			p.mu.Lock()
			if t.id == id {
				t.stop = nil // its next call finds out
				t.silent = time.AfterFunc(p.quiet, func() { p.lose(t, id, true, "it went quiet") })
			}
			p.mu.Unlock()
			return
		case news.Leaves:
			p.lose(t, id, false, "it is stopping")
			return
		case news.Error != "":
			p.mu.Lock()
			t.errs++
			last := t.errs >= mostErrors
			name := ""
			if t.id == id {
				name = t.worker.Name
				if last {
					p.free(t)
					t.ended <- outcome{err: fmt.Errorf("on worker %s: %s", name, news.Error)}
				}
			}
			p.mu.Unlock()
			if !last {
				p.lose(t, id, false, news.Error)
			}
			return
		case news.Result != nil:
			p.mu.Lock()
			if t.id == id {
				p.free(t)
				t.ended <- outcome{res: *news.Result, output: news.Output}
			}
			p.mu.Unlock()
			return
		}
	}
}

// serve lets a worker fetch from this repository. It can't push.
func (p *Pool) serve(w http.ResponseWriter, r *http.Request) {
	const service = "git-upload-pack"
	args := []string{"-c", "uploadpack.allowAnySHA1InWant=true", "upload-pack", "--stateless-rpc"}
	body := io.Reader(r.Body)
	switch {
	case r.Method == http.MethodGet && r.URL.Path == GitPath+"/info/refs" && r.URL.Query().Get("service") == service:
		args = append(args, "--http-backend-info-refs")
	case r.Method == http.MethodPost && r.URL.Path == GitPath+"/"+service:
		if r.Header.Get("Content-Encoding") == "gzip" {
			unzipped, err := gzip.NewReader(body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			body = unzipped
		}
	default:
		http.Error(w, "workers can only fetch", http.StatusForbidden)
		return
	}
	cmd := exec.CommandContext(r.Context(), "git", append(args, ".")...)
	cmd.Dir, cmd.Env, cmd.WaitDelay = p.repo.Dir, cleanEnv(), time.Second
	version := r.Header.Get("Git-Protocol")
	if version == "version=1" || version == "version=2" {
		cmd.Env = append(cmd.Env, "GIT_PROTOCOL="+version)
	}
	var said bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = body, w, &said
	w.Header().Set("Cache-Control", "no-cache")
	if r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "application/x-"+service+"-advertisement")
		if version != "version=2" {
			fmt.Fprintf(w, "%04x# service=%s\n0000", len("0000# service=\n")+len(service), service)
		}
	} else {
		w.Header().Set("Content-Type", "application/x-"+service+"-result")
	}
	if err := cmd.Run(); err != nil && r.Context().Err() == nil {
		fmt.Fprintf(p.out, "a worker couldn't fetch: %v\n%s", err, &said)
	}
}

// PoolStatus is what workers there are, and what waits for one.
type PoolStatus struct {
	Workers []WorkerStatus `json:"workers"`
	Wanted  *int           `json:"wanted,omitempty"`   // how many there should be, if that changes
	Waiting map[string]int `json:"waiting,omitempty"`  // jobs, by kind
	NoTaker []string       `json:"no_taker,omitempty"` // kinds that wait and that no worker takes
	Next    []PoolJob      `json:"next,omitempty"`     // the jobs that wait, in the order they came, but not all of many
}

// PoolJob is a job that runs on a worker or waits for one.
type PoolJob struct {
	Check  string    `json:"check"`
	Kind   string    `json:"kind"`
	Commit string    `json:"commit,omitempty"` // unless the check only gets some of its files
	Aside  bool      `json:"aside,omitempty"`  // nobody waits for the answer
	Since  time.Time `json:"since"`            // when it started, or began to wait
}

// mostNext is how many of the jobs that wait the status names.
const mostNext = 20

func (t *task) status(since time.Time) PoolJob {
	j := PoolJob{Check: t.job.Check, Kind: t.job.Kind, Commit: t.job.Commit, Aside: t.job.Aside, Since: since}
	if t.job.Files != nil {
		j.Commit = ""
	}
	return j
}

// WorkerStatus is one of them.
type WorkerStatus struct {
	Offer
	Running map[string]int `json:"running,omitempty"`
	Jobs    []PoolJob      `json:"jobs,omitempty"` // the same ones, longest first
}

func (p *Pool) changes() <-chan struct{} { return p.news }

func (p *Pool) status() *PoolStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := &PoolStatus{Workers: []WorkerStatus{}, Wanted: p.wanted}
	jobs := map[*poolWorker][]PoolJob{}
	for _, t := range p.running {
		jobs[t.worker] = append(jobs[t.worker], t.status(t.given))
	}
	for _, w := range p.workers {
		if p.here(w) {
			slices.SortFunc(jobs[w], func(a, b PoolJob) int { return a.Since.Compare(b.Since) })
			running := maps.Clone(w.running)
			maps.DeleteFunc(running, func(_ string, n int) bool { return n == 0 })
			s.Workers = append(s.Workers, WorkerStatus{w.Offer, running, jobs[w]})
		}
	}
	slices.SortFunc(s.Workers, func(a, b WorkerStatus) int { return cmp.Compare(a.Name, b.Name) })
	for _, t := range p.waiting {
		if len(s.Next) < mostNext {
			s.Next = append(s.Next, t.status(t.queued))
		}
		if s.Waiting == nil {
			s.Waiting = map[string]int{}
		}
		if s.Waiting[t.job.Kind]++; s.Waiting[t.job.Kind] == 1 && !p.served(t.job.Kind) {
			s.NoTaker = append(s.NoTaker, t.job.Kind)
		}
	}
	return s
}

func (s *PoolStatus) String() string {
	var b bytes.Buffer
	if len(s.Workers) == 0 {
		b.WriteString("no workers are connected\n")
	}
	for _, w := range s.Workers {
		fmt.Fprintf(&b, "%s takes %s", w.Name, w.Offer)
		if len(w.Running) > 0 {
			fmt.Fprintf(&b, "; runs %s", counts(w.Running))
		}
		b.WriteString("\n")
	}
	if s.Wanted != nil && *s.Wanted != len(s.Workers) {
		fmt.Fprintf(&b, "there should be %s\n", plural(*s.Wanted, "worker"))
	}
	if len(s.Waiting) > 0 {
		fmt.Fprintf(&b, "waiting for a worker: %s\n", counts(s.Waiting))
	}
	if len(s.NoTaker) > 0 {
		fmt.Fprintf(&b, "no worker takes %s\n", strings.Join(s.NoTaker, ", "))
	}
	return b.String()
}

func (o Offer) String() string { return fmt.Sprintf("%s, at most %d at once", counts(o.Take), o.Most) }

func counts(n map[string]int) string {
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(n)) {
		parts = append(parts, fmt.Sprintf("%s=%d", k, n[k]))
	}
	return strings.Join(parts, ",")
}
