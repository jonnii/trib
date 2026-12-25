package engine

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testPassword = "a password for the tests"

// pooled makes a fixture hand its checks to workers, which connect to the returned address.
func pooled(t *testing.T, f *fixture) (p *Pool, address string) {
	t.Helper()
	p = newPool(f.repo, testPassword, f.Trib.out)
	p.quiet = 5 * time.Second
	f.backend = p
	server := httptest.NewServer(p)
	t.Cleanup(server.Close)
	return p, server.URL
}

// worker is a machine with a clone of its own, that works until the returned function is
// called or the test ends.
func worker(t *testing.T, a *fixture, address, take string, most int) (stop func()) {
	t.Helper()
	return closingWorker(t, a, context.Background(), address, take, most)
}

// closingWorker takes no more work once closing is cancelled.
func closingWorker(t *testing.T, a *fixture, closing context.Context, address, take string, most int) (stop func()) {
	t.Helper()
	dir := t.TempDir()
	if _, err := (Repo{Dir: dir}).run("clone", "-q", a.git("remote", "get-url", "origin"), "."); err != nil {
		t.Fatal(err)
	}
	// It gets nothing from the remote, only from the watcher.
	if _, err := (Repo{Dir: dir}).run("remote", "remove", "origin"); err != nil {
		t.Fatal(err)
	}
	repo, out := Repo{Dir: dir}, &bytes.Buffer{}
	w := newTrib(repo, newLocal(repo, 1), out)
	limits, err := ParseTake(take)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Work(ctx, closing, address, testPassword, limits, most) }()
	stopped := false
	stop = func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Work returned %v", err)
		}
		if t.Failed() {
			w.out.(*lockedWriter).mu.Lock()
			defer w.out.(*lockedWriter).mu.Unlock()
			t.Logf("the worker said:\n%s", out)
		}
	}
	t.Cleanup(stop)
	return stop
}

// unpushed is a job for a commit that is only in the watcher's repository.
func (f *fixture) unpushed(command, kind string) Job {
	f.t.Helper()
	commit, err := f.repo.commitTree(context.Background(), "not on any branch: "+command+"\n", f.git("rev-parse", "HEAD^{tree}"))
	if err != nil {
		f.t.Fatal(err)
	}
	return Job{Check: "c", Command: command, Commit: commit, Kind: StageName(kind)}
}

func TestWorkersLandWork(t *testing.T) {
	a, b := twoMachines(t)
	_, address := pooled(t, b)
	worker(t, a, address, "fast=2", 2)
	a.work("good-work", "file", "x")
	a.handOver()
	work := a.git("rev-parse", "HEAD")
	stop := b.watch()
	eventually(t, "it landed", func() bool {
		a.git("fetch", "-q", "origin")
		ok, err := a.repo.contains("origin/main", work)
		return err == nil && ok
	})
	eventually(t, "the tag moved", func() bool { return a.sharedTag() == a.atRemote("refs/heads/main") })
	stop()
	if !strings.Contains(b.said(), "worker ") {
		t.Errorf("doesn't mention the worker:\n%s", b.said())
	}
}

func TestAWorkerGetsWhatNoBranchHas(t *testing.T) {
	a, b := twoMachines(t)
	p, address := pooled(t, b)
	worker(t, a, address, "other=1", 1)
	var out bytes.Buffer
	job := b.unpushed("echo hello; test $TRIB_SLOT = 0 && test -d $TMPDIR && test ! -e broken", "fast")
	res, err := p.Run(context.Background(), job, &out)
	if err != nil || !res.Passed || out.String() != "hello\n" {
		t.Fatalf("%+v, %v:\n%s", res, err, &out)
	}
	job.Command = "echo why; exit 1"
	out.Reset()
	if res, err := p.Run(context.Background(), job, &out); err != nil || res.Passed || out.String() != "why\n" {
		t.Fatalf("%+v, %v:\n%s", res, err, &out)
	}
}

// pollingWith checks that a worker has had a chance to ask for another job.
func (p *Pool) pollingWith(busy int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, w := range p.workers {
		if w.asks != nil && w.busy == busy {
			return true
		}
	}
	return false
}

func TestWorkersKeepToTheirLimits(t *testing.T) {
	a, b := twoMachines(t)
	p, address := pooled(t, b)
	dir := t.TempDir()
	hold := func(kind string) Job {
		return b.unpushed("echo $TRIB_SLOT > "+dir+"/"+kind+"-$TRIB_SLOT; until test -e "+dir+"/go; do sleep 0.02; done", kind)
	}
	started := func(kind string) int {
		found, _ := filepath.Glob(dir + "/" + kind + "-*")
		return len(found)
	}
	results := make(chan error, 20)
	run := func(job Job) {
		go func() {
			res, err := p.Run(context.Background(), job, &bytes.Buffer{})
			if err == nil && !res.Passed {
				err = ErrChecksFailed
			}
			results <- err
		}()
	}
	for range 3 {
		run(hold("soak"))
		run(hold("fast"))
		run(hold("gpu"))
	}
	eventually(t, "they wait", func() bool { return len(p.status().Waiting) == 3 })
	worker(t, a, address, "soak=1,fast=4", 3)
	eventually(t, "it is full", func() bool { return started("soak")+started("fast") == 3 })
	// A further request for work while all slots are occupied must wait.
	eventually(t, "a worker poll waiting at capacity", func() bool { return p.pollingWith(3) })
	if started("soak") > 1 || started("soak")+started("fast") != 3 || started("gpu") != 0 {
		t.Errorf("runs %d soaks, %d fast and %d others", started("soak"), started("fast"), started("gpu"))
	}
	if s := p.status().String(); !strings.Contains(s, "no worker takes gpu") {
		t.Errorf("doesn't say that nobody takes some:\n%s", s)
	}
	s := p.status()
	if len(s.Workers) != 1 || len(s.Workers[0].Jobs) != 3 || len(s.Next) != 6 {
		t.Fatalf("want 3 jobs that run and 6 that wait, got %+v", s)
	}
	for _, j := range append(s.Workers[0].Jobs, s.Next...) {
		if j.Check == "" || j.Kind == "" || j.Commit == "" || j.Since.IsZero() {
			t.Errorf("doesn't say all about a job: %+v", j)
		}
	}
	os.WriteFile(dir+"/go", nil, 0o644)
	for range 6 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	worker(t, a, address, "other=3", 3)
	for range 3 {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
}

func TestWhatSomebodyWaitsForGoesFirst(t *testing.T) {
	p := newPool(Repo{}, testPassword, &bytes.Buffer{})
	w := &poolWorker{Name: "w", Take: map[string]int{Other: 1}, Most: 1, running: map[string]int{}}
	for _, job := range []Job{{Check: "search", Aside: true}, {Check: "soak", Rank: 1}, {Check: "land"}, {Check: "land too"}, {Check: "hotfix", Urgent: true}} {
		p.put(&task{job: job, ctx: context.Background()})
	}
	for _, want := range []CheckName{"hotfix", "land", "land too", "soak", "search"} {
		asks := make(chan attemptID, 1)
		w.asks = asks
		p.offer(w)
		got := p.running[<-asks]
		if got.job.Check != want {
			t.Errorf("got %s, want %s", got.job.Check, want)
		}
		p.free(got)
	}
}

func TestAJobSurvivesItsWorker(t *testing.T) {
	a, b := twoMachines(t)
	p, address := pooled(t, b)
	dir := t.TempDir()
	stop := worker(t, a, address, "fast=1", 1)
	job := b.unpushed("echo ran >> "+dir+"/log; until test -e "+dir+"/go; do sleep 0.02; done", "fast")
	turns := make(chan bool, 10)
	job.Turn = func(running bool) { turns <- running }
	ended := make(chan outcome, 1)
	go func() {
		res, err := p.Run(context.Background(), job, &bytes.Buffer{})
		ended <- outcome{res: res, err: err}
	}()
	ran := func() int {
		data, _ := os.ReadFile(dir + "/log")
		return strings.Count(string(data), "ran")
	}
	eventually(t, "it runs", func() bool { return ran() == 1 })
	stop()
	worker(t, a, address, "fast=1", 1)
	eventually(t, "it runs on the other", func() bool { return ran() == 2 })
	os.WriteFile(dir+"/go", nil, 0o644)
	if o := <-ended; o.err != nil || !o.res.Passed {
		t.Errorf("%+v, %v", o.res, o.err)
	}
	close(turns)
	var said []bool
	for running := range turns {
		said = append(said, running)
	}
	if !slices.Equal(said, []bool{true, false, true}) {
		t.Errorf("want it to say that it runs, waits and runs again, got %v", said)
	}
}

// Between the two there can be something that passes on what a worker says only once it is
// done, and that ends whatever takes long.
func TestAJobCanTakeLongerThanACall(t *testing.T) {
	a, b := twoMachines(t)
	p, address := pooled(t, b)
	p.quiet = 500 * time.Millisecond
	at, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(at)
	var calls atomic.Int32
	between := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, JobPath) {
			calls.Add(1)
			ctx, cancel := context.WithTimeout(r.Context(), 400*time.Millisecond)
			defer cancel()
			defer context.AfterFunc(ctx, func() { http.NewResponseController(w).SetReadDeadline(time.Now()) })()
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, "that took too long", http.StatusRequestTimeout)
				return
			}
			r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
		}
		proxy.ServeHTTP(w, r)
	}))
	defer between.Close()
	ctx, stop := context.WithCancel(context.Background())
	w := &workshop{Trib: a.Trib, client: workClient, base: between.URL, password: testPassword, beat: 20 * time.Millisecond, callFor: 100 * time.Millisecond,
		offer: Offer{Name: "a", Take: map[string]int{"fast": 1}, Most: 1}}
	done := make(chan struct{})
	go func() { defer close(done); w.run(ctx, ctx) }()
	defer func() { stop(); <-done }()
	dir := t.TempDir()
	res, err := p.Run(context.Background(), b.unpushed("echo ran >> "+dir+"/log; sleep 1.5; echo said", "fast"), &bytes.Buffer{})
	if ran, _ := os.ReadFile(dir + "/log"); err != nil || !res.Passed || string(ran) != "ran\n" || calls.Load() < 5 {
		t.Errorf("%+v, %v, ran %q in %d calls", res, err, ran, calls.Load())
	}

	// Nobody wants to know any more, which the next call finds out.
	ctx2, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() {
		_, err := p.Run(ctx2, b.unpushed("echo $$ > "+dir+"/pid; sleep 30", "fast"), &bytes.Buffer{})
		ended <- err
	}()
	eventually(t, "it runs", func() bool { data, _ := os.ReadFile(dir + "/pid"); return len(data) > 1 })
	cancel()
	<-ended
	eventually(t, "it stops", func() bool {
		data, _ := os.ReadFile(dir + "/pid")
		return exec.Command("kill", "-0", strings.TrimSpace(string(data))).Run() != nil
	})
}

func TestAJobThatStopsWorkersFails(t *testing.T) {
	a, b := twoMachines(t)
	p, address := pooled(t, b)
	p.quiet = 100 * time.Millisecond
	// These take a job, say that they have it, and are never heard of again.
	ended := make(chan outcome, 1)
	var out bytes.Buffer
	go func() {
		res, err := p.Run(context.Background(), b.unpushed("true", "fast"), &out)
		ended <- outcome{res: res, err: err}
	}()
	w := &workshop{Trib: a.Trib, client: workClient, base: address, password: testPassword}
	// The first two are the same worker, which is there again, so it only lost its connection.
	for _, name := range []string{"a", "a", "b"} {
		w.offer = Offer{Name: name, Take: map[string]int{"fast": 1}, Most: 1}
		sent, err := w.next(context.Background())
		if err != nil || sent == nil {
			t.Fatal(sent, err)
		}
		if _, err := w.post(context.Background(), JobPath+sent.ID, strings.NewReader("{}\n")); err != nil {
			t.Fatal(err)
		}
	}
	if o := <-ended; o.err != nil || o.res.Passed || !strings.Contains(out.String(), "went away") {
		t.Errorf("%+v, %v:\n%s", o.res, o.err, &out)
	}
}

func TestAWorkerStopsWhatNobodyWaitsFor(t *testing.T) {
	a, b := twoMachines(t)
	p, address := pooled(t, b)
	worker(t, a, address, "fast=1", 1)
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() {
		_, err := p.Run(ctx, b.unpushed("trap 'touch "+dir+"/stopped; exit 1' TERM; touch "+dir+"/runs; while :; do sleep 0.02; done", "fast"), &bytes.Buffer{})
		ended <- err
	}()
	there := func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}
	eventually(t, "it runs", func() bool { return there("runs") })
	cancel()
	if err := <-ended; !errors.Is(err, context.Canceled) {
		t.Errorf("Run returned %v", err)
	}
	eventually(t, "it was stopped", func() bool { return there("stopped") })
	if res, err := p.Run(context.Background(), b.unpushed("true", "fast"), &bytes.Buffer{}); err != nil || !res.Passed {
		t.Errorf("the worker takes nothing after that: %+v, %v", res, err)
	}
}

func TestWorkersNeedThePassword(t *testing.T) {
	a, b := twoMachines(t)
	_, address := pooled(t, b)
	w := &workshop{Trib: a.Trib, client: workClient, base: address, password: "another one", offer: Offer{Name: "w", Most: 1}}
	if job, err := w.next(context.Background()); err == nil || job != nil || !strings.Contains(err.Error(), "wrong password") {
		t.Errorf("got %v, %v", job, err)
	}
	if err := b.Workers("127.0.0.1:0", "short"); err == nil {
		t.Error("a short password will do")
	}
}

func TestWorkersCanOnlyFetch(t *testing.T) {
	_, b := twoMachines(t)
	_, address := pooled(t, b)
	ask := func(method, path, password string) int {
		req, _ := http.NewRequest(method, address+path, nil)
		req.SetBasicAuth("trib-work", password)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	for path, want := range map[string]int{
		"/info/refs?service=git-upload-pack":  http.StatusOK,
		"/info/refs?service=git-receive-pack": http.StatusForbidden,
		"/config":                             http.StatusForbidden,
		"/HEAD":                               http.StatusForbidden,
	} {
		if got := ask(http.MethodGet, GitPath+path, testPassword); got != want {
			t.Errorf("%s answers %d, want %d", path, got, want)
		}
		if got := ask(http.MethodGet, GitPath+path, "another one"); got != http.StatusUnauthorized {
			t.Errorf("%s without the password answers %d", path, got)
		}
	}
	if got := ask(http.MethodPost, GitPath+"/git-receive-pack", testPassword); got != http.StatusForbidden {
		t.Errorf("a push answers %d", got)
	}
}

func TestAWorkerStartsWithAnEmptyRepository(t *testing.T) {
	_, b := twoMachines(t)
	b.git("tag", "confidence/fast", "main")
	_, address := pooled(t, b)
	dir := Repo{Dir: t.TempDir()}
	if _, err := dir.run("init", "-q"); err != nil {
		t.Fatal(err)
	}
	// Git speaks two versions of its protocol, and the older one is asked for by some settings.
	for _, version := range []string{"2", "0"} {
		if _, err := dir.run("config", "protocol.version", version); err != nil {
			t.Fatal(err)
		}
		w := &workshop{Trib: newTrib(dir, newLocal(dir, 1), io.Discard), base: address, password: testPassword}
		job := b.unpushed("version "+version, "fast")
		if err := w.get(context.Background(), &SentJob{Job: job.wire()}); err != nil {
			t.Fatalf("with version %s: %v", version, err)
		}
		if _, err := dir.commit("confidence/fast"); err != nil {
			t.Error(err)
		}
	}
	if config, err := os.ReadFile(filepath.Join(dir.Dir, ".git", "config")); err != nil || strings.Contains(string(config), "extraHeader") {
		t.Errorf("the password stays in the settings: %s, %v", config, err)
	}
}

func TestChecksDontSeeTheWorkPassword(t *testing.T) {
	t.Setenv(WorkPasswordVariable, testPassword)
	t.Setenv(MetricsTokenVariable, testPassword)
	for _, kv := range cleanEnv() {
		if strings.HasPrefix(kv, WorkPasswordVariable) || strings.HasPrefix(kv, MetricsTokenVariable) {
			t.Error("checks get", kv)
		}
	}
}

func TestWhatWasGivenUpIsGivenUpEverywhere(t *testing.T) {
	a, b := twoMachines(t)
	b.write(".gitignore", "built\n")
	b.git("commit", "-q", "-m", "ignore what is built")
	b.git("push", "-q", "origin", "main")
	p, address := pooled(t, b)
	worker(t, a, address, "fast=1", 1)
	run := func() bool {
		t.Helper()
		job := Job{Check: "c", Command: "test -e built && warm=yes; touch built; echo ${warm:-no}", Commit: b.git("rev-parse", "main"), Kind: "fast", Keep: true}
		var out bytes.Buffer
		if res, err := p.Run(context.Background(), job, &out); err != nil || !res.Passed {
			t.Fatalf("%+v, %v", res, err)
		}
		return strings.TrimSpace(out.String()) == "yes"
	}
	if run() || !run() {
		t.Error("a worker doesn't start from what the last run left")
	}
	p.mu.Lock()
	p.since["c"] = "now" // as if another worker had got the job that forgets
	p.mu.Unlock()
	if run() {
		t.Error("it used what can't be trusted")
	}
}

func TestParseTake(t *testing.T) {
	if take, err := ParseTake("fast=4, soak=3"); err != nil || take["fast"] != 4 || take["soak"] != 3 {
		t.Errorf("got %v, %v", take, err)
	}
	for _, bad := range []string{"", "fast", "fast=0", "fast=x", "fast=1,fast=2"} {
		if _, err := ParseTake(bad); err == nil {
			t.Errorf("%q will do", bad)
		}
	}
}

func TestLandingAndSlowChecksDontShareAWorker(t *testing.T) {
	a, b := twoMachines(t)
	p, address := pooled(t, b)
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	starts := func(name string) int { data, _ := os.ReadFile(at(name)); return bytes.Count(data, []byte("x")) }
	turns := make(chan bool, 10)
	run := func(name, kind string, rank int, backend Backend) chan bool {
		done := make(chan bool, 1)
		job := b.unpushed("echo x >> "+at(name)+"; until test -e "+at(name+"-ends")+"; do sleep 0.02; done", kind)
		job.Check, job.Rank = CheckName(name), rank
		if name == "soak" {
			job.Turn = func(running bool) { turns <- running }
		}
		go func() {
			res, err := backend.Run(context.Background(), job, &bytes.Buffer{})
			if err != nil || !res.Passed {
				t.Errorf("%s: %+v, %v", name, res, err)
			}
			done <- true
		}()
		return done
	}
	end := func(name string, done chan bool) {
		t.Helper()
		if err := os.WriteFile(at(name+"-ends"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		<-done
	}

	worker(t, a, address, "fast=2,other=1", 2)
	soak := run("soak", "soak", 1, behindOf(p))
	eventually(t, "the soak runs", func() bool { return starts("soak") == 1 })
	test := run("test", "fast", 0, p)
	eventually(t, "landing took its place", func() bool { return starts("test") == 1 })
	vet := run("vet", "fast", 0, p)
	eventually(t, "both run", func() bool { return starts("vet") == 1 })
	end("vet", vet)
	eventually(t, "another poll while the soak stays queued", func() bool {
		return p.pollingWith(1) && p.status().Waiting["soak"] == 1
	})
	if starts("soak") != 1 {
		t.Error("the soak ran next to landing")
	}

	// Another worker has room for it, and then nothing has to stop.
	worker(t, a, address, "fast=2,other=1", 2)
	eventually(t, "the soak runs elsewhere", func() bool { return starts("soak") == 2 })
	var more []chan bool
	for _, name := range []string{"one", "two"} {
		more = append(more, run(name, "fast", 0, p))
	}
	eventually(t, "one runs next to the test", func() bool { return starts("one")+starts("two") == 1 })
	eventually(t, "the other fast check stays queued", func() bool { return p.status().Waiting["fast"] == 1 })
	if starts("soak") != 2 || starts("one")+starts("two") != 1 {
		t.Errorf("the soak started %d times, and %d more run", starts("soak"), starts("one")+starts("two"))
	}
	os.WriteFile(at("one-ends"), nil, 0o644)
	end("two", more[1])
	<-more[0]

	// It doesn't give way forever.
	end("soak", soak)
	for _, want := range []bool{true, false, true} {
		if got := <-turns; got != want {
			t.Errorf("it said %v, want %v", got, want)
		}
	}
	end("test", test)
}

func TestASlowCheckDoesntGiveWayForever(t *testing.T) {
	a, b := twoMachines(t)
	p, address := pooled(t, b)
	p.patience = 300 * time.Millisecond
	worker(t, a, address, "fast=2,other=1", 2)
	dir := t.TempDir()
	landed := make(chan error, 1)
	go func() {
		_, err := p.Run(context.Background(), b.unpushed("touch "+dir+"/runs; until test -e "+dir+"/go; do sleep 0.02; done", "fast"), &bytes.Buffer{})
		landed <- err
	}()
	eventually(t, "it runs", func() bool { _, err := os.Stat(dir + "/runs"); return err == nil })
	job := b.unpushed("true", "soak")
	job.Rank = 1
	if res, err := behindOf(p).Run(context.Background(), job, &bytes.Buffer{}); err != nil || !res.Passed || res.Queue < p.patience {
		t.Errorf("%+v, %v", res, err)
	}
	os.WriteFile(dir+"/go", nil, 0o644)
	if err := <-landed; err != nil {
		t.Error(err)
	}
}

func TestWhatHasToMakeRoom(t *testing.T) {
	soak := Job{Check: "soak", Kind: "soak", Rank: 1, Behind: true}
	background := Job{Check: "background", Kind: "soak", Rank: 1, Behind: true, Aside: true}
	page := Job{Check: "page", Kind: "staging", Rank: 2}
	test := Job{Check: "test", Kind: "fast"}
	for _, c := range []struct {
		name    string
		running []Job
		comes   Job
		ages    time.Duration // of what runs
		want    string        // what runs after that
	}{
		{"an environment before the background", []Job{background}, page, 0, "page"},
		{"an environment before a slow check", []Job{soak}, page, 0, "page"},
		{"a slow check before the background", []Job{background}, soak, 0, "soak"},
		{"the background waits", []Job{soak}, background, 0, "soak"},
		{"one slow check waits for another", []Job{soak}, Job{Check: "next", Kind: "soak", Rank: 1, Behind: true}, 0, "soak"},
		{"landing goes on", []Job{test}, page, 0, "page test"},
		{"stopping landing's neighbour is enough", []Job{background, page}, test, 0, "page test"},
		{"it has waited for long enough", []Job{background}, page, maxBehind, "background"},
	} {
		p := newPool(Repo{}, testPassword, &bytes.Buffer{})
		w := &poolWorker{Name: "w", Take: map[string]int{"fast": 2, Other: 1}, Most: 2, running: map[string]int{}}
		if len(c.running) == 2 {
			w.Take[Other] = 2
		}
		p.workers["w"] = w
		put := func(job Job, age time.Duration) {
			w.asks = make(chan attemptID, 1)
			p.put(&task{job: job, ctx: context.Background(), came: time.Now().Add(-age)})
		}
		for _, job := range c.running {
			put(job, c.ages)
		}
		put(c.comes, 0)
		var got []string
		for _, r := range p.running {
			r.silent.Stop()
			got = append(got, string(r.job.Check))
		}
		slices.Sort(got)
		if strings.Join(got, " ") != c.want || len(p.waiting)+len(got) != len(c.running)+1 {
			t.Errorf("%s: runs %v, and %d wait", c.name, got, len(p.waiting))
		}
	}
}

func TestHalvesOfACheckGoToDifferentWorkers(t *testing.T) {
	p := newPool(Repo{}, testPassword, &bytes.Buffer{})
	ask := func(name string) {
		w := p.workers[name]
		if w == nil {
			w = &poolWorker{Name: name, Take: map[string]int{Other: 2}, Most: 2, running: map[string]int{}}
			p.workers[name] = w
		}
		w.asks = make(chan attemptID, 1)
	}
	one, two := &task{job: Job{Check: "one"}, ctx: context.Background()}, &task{job: Job{Check: "two"}, ctx: context.Background()}
	p.warm["one"], p.warm["two"] = "a", "a" // from when there was only that one
	ask("a")
	ask("b")
	p.put(one)
	ask("a")
	p.put(two)
	defer one.silent.Stop()
	defer two.silent.Stop()
	if one.worker.Name != "a" || two.worker.Name != "b" {
		t.Errorf("they run on %s and %s", one.worker.Name, two.worker.Name)
	}
}

func TestAWorkerFinishesWhatItHas(t *testing.T) {
	a, b := twoMachines(t)
	p, address := pooled(t, b)
	dir := t.TempDir()
	closing, last := context.WithCancel(context.Background())
	defer last()
	first := closingWorker(t, a, closing, address, "fast=2", 2)
	ended := make(chan bool, 1)
	go func() {
		res, err := p.Run(context.Background(), b.unpushed("echo x >> "+dir+"/ran; until test -e "+dir+"/go; do sleep 0.02; done", "fast"), &bytes.Buffer{})
		ended <- err == nil && res.Passed
	}()
	eventually(t, "it runs", func() bool { _, err := os.Stat(dir + "/ran"); return err == nil })
	last()
	eventually(t, "it takes no more", func() bool { return p.load().workers == 0 })
	next := make(chan bool, 1)
	go func() {
		res, err := p.Run(context.Background(), b.unpushed("true", "fast"), &bytes.Buffer{})
		next <- err == nil && res.Passed
	}()
	eventually(t, "the second job waits for a new worker", func() bool { return p.status().Waiting["fast"] == 1 })
	if len(next) > 0 {
		t.Error("it took another job")
	}
	worker(t, a, address, "fast=2", 2)
	if !<-next {
		t.Error("the other worker didn't do it")
	}
	os.WriteFile(dir+"/go", nil, 0o644)
	if !<-ended {
		t.Error("it didn't finish")
	}
	if data, _ := os.ReadFile(dir + "/ran"); string(data) != "x\n" {
		t.Errorf("it ran again: %q", data)
	}
	first()
}

// Git leaves its locks behind when it is killed.
func TestAWorkerFinishesFetchingForAStoppedJob(t *testing.T) {
	a, b := twoMachines(t)
	_, address := pooled(t, b)
	w := &workshop{Trib: a.Trib, base: address, password: testPassword}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	job := b.unpushed("true", "fast")
	if err := w.get(ctx, &SentJob{Job: job.wire()}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.repo.git("cat-file", "-e", job.Commit); err != nil {
		t.Error(err)
	}
}

func TestALeftoverLockDoesNotFailJobs(t *testing.T) {
	a, b := twoMachines(t)
	_, address := pooled(t, b)
	a.work("other", "other", "")
	a.git("push", "-q", "origin", "other")
	b.git("fetch", "-q", "origin")
	lock := filepath.Join(a.repo.Dir, ".git/refs/remotes/origin/other.lock")
	a.git("update-ref", "-d", "refs/remotes/origin/other")
	if err := errors.Join(os.MkdirAll(filepath.Dir(lock), 0o755), os.WriteFile(lock, nil, 0o644)); err != nil {
		t.Fatal(err)
	}
	w := &workshop{Trib: a.Trib, base: address, password: testPassword}
	if err := w.get(t.Context(), &SentJob{Job: b.unpushed("true", "fast").wire()}); err != nil {
		t.Error(err)
	}
	if !strings.Contains(a.out.String(), "not all branches") {
		t.Errorf("the lock was no problem:\n%s", a.out)
	}
}
