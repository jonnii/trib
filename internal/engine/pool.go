package engine

import (
	"bytes"
	"cmp"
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
)

// Other is how a worker says that it takes every kind of work that it doesn't name.
const Other = "other"

const (
	workQuiet  = 30 * time.Second // how long a worker can say nothing before its job goes to another
	workBeat   = 3 * time.Second  // how often it says that it is still there
	nextWait   = 25 * time.Second // how long it waits for a job before it asks again
	mostLosses = 2                // how many workers a job may take down with it
	mostErrors = 2                // how many times workers may fail to run it
	linger     = time.Minute      // how long a commit stays on the remote for more checks of it
)

// jobRefs has the commits that workers have to check and that no branch has yet.
const jobRefs = tribRefs + "jobs/"

// Pool is a backend that hands jobs to workers on other machines. They connect to it, so
// it doesn't have to know where they are or how many there will be.
type Pool struct {
	repo     Repo
	branch   string
	out      io.Writer
	password string
	quiet    time.Duration

	mu      sync.Mutex
	waiting []*task // in the order they came
	running map[string]*task
	workers map[string]*poolWorker
	since   map[string]string // when what earlier runs of a check left was last given up, by check
	warm    map[string]string // the worker that last ran a check

	refs   sync.Mutex // held while the remote's copies change, so a new one can't be deleted
	copies map[string]*copied
}

// task is a job that somebody waits for.
type task struct {
	job    Job
	ref    string // where the remote has the commit, if no branch has it
	ctx    context.Context
	ended  chan outcome
	queued time.Time
	took   time.Duration // to find a worker

	id           string // of this attempt
	worker       *poolWorker
	lane         string // what it counts as there
	silent       *time.Timer
	losses, errs int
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
	seen    time.Time
	busy    int
	running map[string]int
	asks    chan *task // where it waits for a job, or nil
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
	Branch string `json:"branch"`
	Ref    string `json:"ref,omitempty"`
	Since  string `json:"since,omitempty"`
	Doubts bool   `json:"doubts,omitempty"`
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
}

func newPool(repo Repo, password string, out io.Writer) *Pool {
	return &Pool{repo: repo, password: password, out: out, quiet: workQuiet,
		running: map[string]*task{}, workers: map[string]*poolWorker{}, since: map[string]string{},
		warm: map[string]string{}, copies: map[string]*copied{}}
}

// Workers has checks run on workers that connect to addr, instead of on this machine.
func (t *Trib) Workers(addr, password string) error {
	if len(password) < shortestWorkPassword {
		return fmt.Errorf("%s needs at least %d characters", WorkPasswordVariable, shortestWorkPassword)
	}
	if t.local {
		return errors.New("workers get the commits from the remote, so -workers can't go with -local")
	}
	if remote, err := t.repo.hasRemote(); err != nil || !remote {
		return errors.Join(err, fmt.Errorf("workers get the commits from the remote, and there is none named %s", remoteName))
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

// begin tells the pool which branch the work is for, and deletes what a watcher that stopped
// left on the remote.
func (p *Pool) begin(ctx context.Context, branch string) {
	p.refs.Lock()
	defer p.refs.Unlock()
	p.branch = branch
	out, err := p.repo.remoteGit(ctx, "ls-remote", "--refs", remoteName, jobRefs+branch+"/*")
	args := []string{"push", "--quiet", "--no-verify", remoteName}
	for line := range strings.Lines(out) {
		if f := strings.Fields(line); len(f) == 2 {
			args = append(args, ":"+f[1])
		}
	}
	if err == nil && len(args) > 4 {
		_, err = p.repo.remoteGit(ctx, args...)
	}
	if err != nil && ctx.Err() == nil {
		fmt.Fprintf(p.out, "couldn't clean up after earlier checks: %v\n", err)
	}
}

// Run waits until a worker has an answer. If a worker goes away, another one gets the job.
func (p *Pool) Run(ctx context.Context, job Job, out io.Writer) (res Result, err error) {
	start := time.Now()
	ref, done, err := p.share(ctx, job.Commit)
	if err != nil {
		return res, err
	}
	defer done()
	shared := time.Since(start)

	t := &task{job: job, ref: ref, ctx: ctx, ended: make(chan outcome, 1), queued: time.Now()}
	p.mu.Lock()
	if job.Forget {
		p.since[job.Check] = time.Now().Format(time.RFC3339Nano)
	}
	p.put(t)
	p.mu.Unlock()
	notice := time.NewTimer(p.quiet)
	defer notice.Stop()
	for {
		select {
		case o := <-t.ended:
			o.res.Queue += t.took
			o.res.Setup += shared
			if o.err == nil {
				_, o.err = out.Write(o.output)
			}
			return o.res, o.err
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
		if _, ok := w.lane(kind); ok && p.here(w) {
			return true
		}
	}
	return false
}

func (p *Pool) here(w *poolWorker) bool {
	return w.asks != nil || w.busy > 0 || time.Since(w.seen) < p.quiet
}

// The functions from here to give need the lock.

// put gives a job to a worker that waits for one, or else keeps it until one has room.
func (p *Pool) put(t *task) {
	var best *poolWorker
	for _, w := range p.workers {
		if w.asks == nil || !w.room(t.job.Kind) {
			continue
		}
		// The one that ran it last has what that left, and otherwise the emptiest is best.
		if best == nil || w.Name == p.warm[t.job.Check] || best.Name != p.warm[t.job.Check] && w.busy < best.busy {
			best = w
		}
	}
	if best == nil {
		p.waiting = append(p.waiting, t)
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
		if w.room(t.job.Kind) && (at < 0 || before(t.job, p.waiting[at].job)) {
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
	return a.Rank < b.Rank
}

func (p *Pool) give(t *task, w *poolWorker) {
	t.id, t.worker = rand.Text(), w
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
	delete(p.running, t.id)
	w.busy--
	w.running[t.lane]--
	t.worker, t.id = nil, ""
	p.offer(w)
}

// lose puts a job back after its worker went away, unless it did that too often.
func (p *Pool) lose(t *task, id string, blame bool, why string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if t.id != id || t.ctx.Err() != nil {
		return
	}
	name := t.worker.Name
	fmt.Fprintf(p.out, "  lost  %-12s on %s, %s\n", t.job.Check, name, why)
	if blame {
		t.losses++
	}
	p.free(t)
	if t.losses >= mostLosses {
		t.ended <- outcome{output: fmt.Appendf(nil, "%d workers went away while they ran this, so it may be what stops them, for example by using all memory\n", t.losses),
			res: Result{Note: "its workers went away"}}
		return
	}
	t.queued = time.Now()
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
	worker.seen = time.Now()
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
	sent := SentJob{ID: t.id, Branch: p.branch, Ref: t.ref, Since: p.since[t.job.Check], Doubts: t.job.Doubt != nil, Job: t.job}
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
	p.mu.Unlock()
	control := http.NewResponseController(w)
	defer context.AfterFunc(t.ctx, func() { control.SetReadDeadline(time.Now()) })()
	lines := json.NewDecoder(r.Body)
	for {
		control.SetReadDeadline(time.Now().Add(p.quiet))
		if t.ctx.Err() != nil {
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
		switch {
		case news.Doubt != nil && t.job.Doubt != nil:
			t.job.Doubt(news.Doubt, news.Took)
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

// copied is a commit that the remote has for workers.
type copied struct {
	users int
	last  time.Time
}

// share makes sure that workers can fetch a commit. A merge that is being checked is on no
// branch yet. The remote keeps it for a while after the last job is done with it.
func (p *Pool) share(ctx context.Context, commit string) (ref string, done func(), err error) {
	p.refs.Lock()
	defer p.refs.Unlock()
	c := p.copies[commit]
	if c == nil {
		if there, err := p.repo.contains(remoteName+"/"+p.branch, commit); err != nil {
			return "", nil, err
		} else if there {
			return "", func() {}, nil
		}
	}
	ref = jobRefs + p.branch + "/" + commit
	if c == nil {
		if _, err := p.repo.remoteGit(ctx, "push", "--quiet", "--no-verify", "--force", remoteName, commit+":"+ref); err != nil {
			return "", nil, err
		}
		c = &copied{}
		p.copies[commit] = c
	}
	c.users++
	return ref, func() {
		// Whoever has the lock may be busy with the network, and nobody should wait for this.
		go func() {
			p.refs.Lock()
			c.users--
			c.last = time.Now()
			p.refs.Unlock()
			time.AfterFunc(linger, p.unshare)
		}()
	}, nil
}

// unshare deletes what nobody has needed for a while.
func (p *Pool) unshare() {
	p.refs.Lock()
	defer p.refs.Unlock()
	args := []string{"push", "--quiet", "--no-verify", remoteName}
	for commit, c := range p.copies {
		if c.users == 0 && time.Since(c.last) >= linger {
			args = append(args, ":"+jobRefs+p.branch+"/"+commit)
			delete(p.copies, commit)
		}
	}
	if len(args) > 4 {
		// What stays behind if this fails goes when trib watch starts again.
		p.repo.remoteGit(context.Background(), args...)
	}
}

// PoolStatus is what workers there are, and what waits for one.
type PoolStatus struct {
	Workers []WorkerStatus `json:"workers"`
	Waiting map[string]int `json:"waiting,omitempty"`  // jobs, by kind
	NoTaker []string       `json:"no_taker,omitempty"` // kinds that wait and that no worker takes
}

// WorkerStatus is one of them.
type WorkerStatus struct {
	Offer
	Running map[string]int `json:"running,omitempty"`
}

func (p *Pool) status() *PoolStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	s := &PoolStatus{Workers: []WorkerStatus{}}
	for _, w := range p.workers {
		if p.here(w) {
			running := maps.Clone(w.running)
			maps.DeleteFunc(running, func(_ string, n int) bool { return n == 0 })
			s.Workers = append(s.Workers, WorkerStatus{w.Offer, running})
		}
	}
	slices.SortFunc(s.Workers, func(a, b WorkerStatus) int { return cmp.Compare(a.Name, b.Name) })
	for _, t := range p.waiting {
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
