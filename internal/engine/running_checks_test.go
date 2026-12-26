package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

type heldCheck struct {
	started chan struct{}
	run     chan struct{}
	finish  chan struct{}
	calls   int
	stopped int
}

func (b *heldCheck) Run(ctx context.Context, job Job, out io.Writer) (Result, error) {
	return b.runQueued(ctx, job, out, nil)
}

func (b *heldCheck) runQueued(ctx context.Context, job Job, out io.Writer, queued chan<- struct{}) (Result, error) {
	b.calls++
	if queued != nil {
		close(queued)
	}
	b.started <- struct{}{}
	select {
	case <-ctx.Done():
		b.stopped++
		return Result{}, ctx.Err()
	case <-b.run:
	}
	job.Turn(true)
	select {
	case <-ctx.Done():
		b.stopped++
		return Result{}, ctx.Err()
	case <-b.finish:
	}
	fmt.Fprint(out, "check failed")
	return Result{Run: time.Second, Twice: true}, nil
}

func TestOrdinaryChecksShareTheirExecution(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var shared runningChecks
		backend := &heldCheck{started: make(chan struct{}, 3), run: make(chan struct{}), finish: make(chan struct{})}
		type answer struct {
			result Result
			err    error
			output string
			turns  []bool
		}
		start := func(ctx context.Context) (<-chan struct{}, <-chan answer) {
			queued, done := make(chan struct{}), make(chan answer, 1)
			go func() {
				var output bytes.Buffer
				var turns []bool
				job := Job{Check: "format", Commit: "commit", Turn: func(running bool) {
					turns = append(turns, running)
				}}
				res, err := shared.run(ctx, backend, backend, job, &output, queued)
				done <- answer{res, err, output.String(), turns}
			}()
			return queued, done
		}

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		queued, first := start(ctx)
		<-queued
		<-backend.started
		queued, second := start(t.Context())
		<-queued
		close(backend.run)
		synctest.Wait()
		queued, third := start(t.Context()) // it is already running
		<-queued
		cancel()
		if got := <-first; !errors.Is(got.err, context.Canceled) {
			t.Fatalf("first waiter got %+v", got)
		}
		close(backend.finish)
		for _, done := range []<-chan answer{second, third} {
			got := <-done
			if got.err != nil || !reflect.DeepEqual(got.result, Result{Run: time.Second, Twice: true}) ||
				got.output != "check failed" || !slices.Equal(got.turns, []bool{true}) {
				t.Fatalf("shared answer = %+v", got)
			}
		}
		if backend.calls != 1 || backend.stopped != 0 {
			t.Fatalf("ran %d times and stopped %d times", backend.calls, backend.stopped)
		}

		_, later := start(t.Context())
		if got := <-later; got.output != "check failed" || backend.calls != 2 {
			t.Fatalf("later answer = %+v after %d runs", got, backend.calls)
		}
	})
}

func TestSharedCheckStopsWhenItsLastWaiterLeaves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var shared runningChecks
		backend := &heldCheck{started: make(chan struct{}, 2), run: make(chan struct{}), finish: make(chan struct{})}
		start := func(ctx context.Context) <-chan error {
			done := make(chan error, 1)
			go func() {
				job := Job{Commit: "commit", Turn: func(bool) {}}
				_, err := shared.run(ctx, backend, nil, job, new(bytes.Buffer), nil)
				done <- err
			}()
			return done
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := start(ctx)
		<-backend.started
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) || backend.stopped != 1 {
			t.Fatalf("last waiter: %v, stopped %d checks", err, backend.stopped)
		}

		done = start(t.Context())
		<-backend.started
		close(backend.run)
		close(backend.finish)
		if err := <-done; err != nil || backend.calls != 2 {
			t.Fatalf("replacement job: %v, ran %d checks", err, backend.calls)
		}
	})
}

func TestShareOnlyTheSamePreparedJob(t *testing.T) {
	f := newFixture(t)
	f.withParts(parts)
	before := f.git("rev-parse", "HEAD")
	f.write("api/changed", "")
	f.git("commit", "-qm", "another tree")
	after := f.git("rev-parse", "HEAD")
	for _, test := range []struct {
		name string
		same bool
	}{
		{name: "web", same: true},
		{name: "api", same: false},
	} {
		config, err := f.repo.config(after)
		if err != nil {
			t.Fatal(err)
		}
		check := plannedCheck{name: test.name, Check: config.Checks[test.name]}
		oldJob, err := f.job(t.Context(), check, before)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.input(check, after); err != nil {
			t.Fatal(err)
		}
		runs := gitRuns(f.repo.Dir)
		newJob, err := f.job(t.Context(), check, after)
		if err != nil {
			t.Fatal(err)
		}
		if test.same && gitRuns(f.repo.Dir) != runs {
			t.Fatal("recreated a checkout for identical filtered files")
		}
		if same := executionOf(oldJob) == executionOf(newJob); same != test.same {
			t.Errorf("%s shares after another tree: %t, want %t", test.name, same, test.same)
		}
	}
}
