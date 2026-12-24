package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// SlotVariable tells a check on a worker which of the jobs at once it is, from 0. Checks that
// need something that a machine has one of, such as a port, can pick theirs by it.
const SlotVariable = "TRIB_SLOT"

// mostOutput is how much of what a job printed a worker sends, from the end.
const mostOutput = 4 << 20

// ParseTake reads how many jobs of each kind a worker takes, such as fast=4,soak=3.
func ParseTake(s string) (map[string]int, error) {
	take := map[string]int{}
	for part := range strings.SplitSeq(s, ",") {
		kind, count, _ := strings.Cut(strings.TrimSpace(part), "=")
		n, err := strconv.Atoi(count)
		if kind == "" || err != nil || n < 1 {
			return nil, fmt.Errorf("-take needs stages and how many of their checks to run at once, such as fast=4,soak=3, and not %q", part)
		}
		if take[kind] > 0 {
			return nil, fmt.Errorf("-take has %s twice", kind)
		}
		take[kind] = n
	}
	return take, nil
}

// errNobody is why a job stops when trib watch doesn't want the answer any more.
var errNobody = errors.New("nobody waits for this any more")

// Work runs jobs for the trib watch at an address, until ctx is cancelled. They share this
// machine's clone, and what their tools keep in their home directory.
func (t *Trib) Work(ctx context.Context, watcher, password string, take map[string]int, most int) error {
	at, err := url.Parse(watcher)
	if err != nil || at.Host == "" || at.Scheme != "http" && at.Scheme != "https" {
		return fmt.Errorf("-for needs the address that trib watch hears workers on, such as http://watcher.internal:7338, and not %q", watcher)
	}
	local, ok := t.backend.(*Local)
	if !ok {
		return errors.New("a worker can't have workers")
	}
	local.slots = make(chan struct{}, most)
	local.numbers = &slotNumbers{}
	host, _ := os.Hostname()
	w := &workshop{Trib: t, local: local, password: password, base: strings.TrimSuffix(watcher, "/"),
		offer: Offer{Name: fmt.Sprintf("%s-%d", host, os.Getpid()), Take: take, Most: most}}
	fmt.Fprintf(t.out, "working for %s as %s, takes %s\n", w.base, w.offer.Name, w.offer)
	defer w.jobs.Wait()
	wait := time.Second
	for {
		// If this machine is what is wrong, another one should get to try.
		pause(ctx, w.rest())
		job, err := w.next(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			fmt.Fprintf(t.out, "trib: can't get work: %v\nretrying in %s\n", err, wait)
			pause(ctx, wait)
			wait = min(wait*2, 10*time.Second)
			continue
		}
		wait = time.Second
		if job != nil {
			w.jobs.Go(func() { w.do(ctx, job) })
		}
	}
}

func pause(ctx context.Context, d time.Duration) {
	if d > 0 {
		select {
		case <-ctx.Done():
		case <-time.After(d):
		}
	}
}

type workshop struct {
	*Trib
	local    *Local
	base     string
	password string
	offer    Offer
	jobs     sync.WaitGroup

	mu      sync.Mutex
	trouble time.Time // when this machine last couldn't run something
}

// workClient has no time limit, since a job has none.
var workClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (w *workshop) post(ctx context.Context, path string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.base+path, body)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth("trib-work", w.password)
	return workClient.Do(req)
}

// next asks for a job, and waits for one. There is none if it returns nothing.
func (w *workshop) next(ctx context.Context) (*SentJob, error) {
	offer, err := json.Marshal(w.offer)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*nextWait)
	defer cancel()
	res, err := w.post(ctx, NextPath, bytes.NewReader(offer))
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusNoContent:
		return nil, nil
	case http.StatusOK:
		var job SentJob
		return &job, json.NewDecoder(res.Body).Decode(&job)
	}
	said, _ := io.ReadAll(io.LimitReader(res.Body, 200))
	return nil, fmt.Errorf("%s: %s", res.Status, strings.TrimSpace(string(said)))
}

// do runs a job, and says how it goes on a connection that stays open. When that ends early,
// nobody wants the answer.
func (w *workshop) do(leaving context.Context, sent *SentJob) {
	job := sent.Job
	fmt.Fprintf(w.out, "  run   %-12s on %s\n", job.Check, short(job.Commit))
	ctx, stop := context.WithCancelCause(leaving)
	defer stop(nil)
	body, news := io.Pipe()
	hungUp := make(chan struct{})
	go func() {
		defer close(hungUp)
		// It outlives a worker that is told to stop, which still says so.
		res, err := w.post(context.WithoutCancel(leaving), JobPath+sent.ID, body)
		if err == nil {
			res.Body.Close()
		}
		stop(errNobody)
		body.CloseWithError(errNobody)
	}()
	var mu sync.Mutex
	lines := json.NewEncoder(news)
	say := func(n JobNews) {
		mu.Lock()
		defer mu.Unlock()
		lines.Encode(n)
	}
	beating, still := context.WithCancel(context.Background())
	defer still()
	go func() {
		for say(JobNews{}); ; say(JobNews{}) {
			pause(beating, workBeat)
			if beating.Err() != nil {
				return
			}
		}
	}()

	if sent.Doubts {
		job.Doubt = func(output []byte, took time.Duration) {
			say(JobNews{Doubt: append([]byte{}, output...), Took: took})
		}
	}
	job.Since = sent.Since
	var output bytes.Buffer
	var res Result
	start := time.Now()
	err := w.get(ctx, sent)
	got := time.Since(start)
	if err == nil {
		res, err = w.local.Run(ctx, job, &output)
	}
	still()
	switch {
	case context.Cause(ctx) == errNobody:
		fmt.Fprintf(w.out, "  stop  %-12s %v\n", job.Check, errNobody)
	case leaving.Err() != nil:
		say(JobNews{Leaves: true})
	case err != nil:
		fmt.Fprintf(w.out, "couldn't run %s: %v\n", job.Check, err)
		w.mu.Lock()
		w.trouble = time.Now()
		w.mu.Unlock()
		say(JobNews{Error: err.Error()})
	default:
		word := "pass"
		if !res.Passed {
			word = "FAIL"
		}
		res.Setup += got
		fmt.Fprintf(w.out, "  %s  %-12s run %s, setup %s, queue %s\n", word, job.Check, round(res.Run), round(res.Setup), round(res.Queue))
		printed := output.Bytes()
		if cut := len(printed) - mostOutput; cut > 0 {
			printed = append(fmt.Appendf(nil, "(%d bytes left out)\n", cut), printed[cut:]...)
		}
		say(JobNews{Result: &res, Output: printed})
	}
	news.Close()
	<-hungUp
}

// rest is how long to leave the work to others, after this machine couldn't run something.
func (w *workshop) rest() time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.trouble.IsZero() {
		return 0
	}
	return 5*time.Second - time.Since(w.trouble)
}

// get makes sure that this machine has the commit of a job.
func (w *workshop) get(ctx context.Context, sent *SentJob) error {
	has := func() bool {
		_, err := w.repo.run("cat-file", "-e", sent.Job.Commit+"^{commit}")
		return err == nil
	}
	if has() {
		return nil
	}
	defer w.repo.lockRefs()()
	if has() {
		return nil // another job was after the same one
	}
	args := []string{"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", remoteName,
		"+refs/heads/" + sent.Branch + ":refs/remotes/" + remoteName + "/" + sent.Branch,
		"+refs/tags/confidence/*:refs/tags/confidence/*",
		"+refs/tags/env/*:refs/tags/env/*"}
	if sent.Ref != "" {
		args = append(args, sent.Ref)
	}
	if _, err := w.repo.remoteGit(ctx, args...); err != nil {
		return err
	}
	if !has() {
		return fmt.Errorf("the remote doesn't have %s", short(sent.Job.Commit))
	}
	return nil
}

// slotNumbers gives each job that runs the smallest number that no other has.
type slotNumbers struct {
	mu   sync.Mutex
	used []bool
}

func (n *slotNumbers) take() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	for i, used := range n.used {
		if !used {
			n.used[i] = true
			return i
		}
	}
	n.used = append(n.used, true)
	return len(n.used) - 1
}

func (n *slotNumbers) back(i int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.used[i] = false
}
