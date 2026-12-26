package engine

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// trib commit runs its checks in a process of their own, so that they outlive it. That
// lets it show a failure as soon as there is one, and stop waiting before they are done.
// The same command run again finds them and goes on from there.
//
// There is one such process per checkout. It holds a lock with its id in it, and writes
// what happens to a log, which the command that waits for it reads.

// abandoned is how long checks go on when nobody waits for them.
const abandoned = 30 * time.Minute

const ErrChecking PendingError = "the checks are still running, so nothing was committed yet"

// progress is a line of the log.
type progress struct {
	ID       string   `json:"id,omitempty"`     // the first line: what is being checked
	Text     string   `json:"text,omitempty"`   // to print
	Failed   string   `json:"failed,omitempty"` // a check that failed, even if it will be made sure of
	Sure     bool     `json:"sure,omitempty"`   // that is done
	Done     bool     `json:"done,omitempty"`   // the last line, with one of the next three
	Trailers []string `json:"trailers,omitempty"`
	Broken   bool     `json:"broken,omitempty"` // checks failed
	Error    string   `json:"error,omitempty"`  // there was no answer
}

// steps is where the process that checks a checkout's staged files leaves its traces.
type steps struct{ lock, log string }

func (r Repo) steps() (steps, error) {
	dir, err := r.git("rev-parse", "--path-format=absolute", "--git-dir")
	if err != nil {
		return steps{}, err
	}
	dir = filepath.Join(dir, "trib")
	return steps{filepath.Join(dir, "commit.lock"), filepath.Join(dir, "commit.log")}, os.MkdirAll(dir, 0o755)
}

// id tells the checks of one attempt to commit from those of another.
func (s *staged) id(clean bool) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s %s %s %t %v", s.tree, s.head, s.stage.Name, clean, s.stage.Checks))
	return fmt.Sprintf("%x", sum[:8])
}

// running says what is being checked now, and by which process. Both are zero if
// nothing is.
func (s steps) running() (id string, pid int, err error) {
	for range 100 {
		f, err := os.OpenFile(s.lock, os.O_RDWR|os.O_CREATE, 0o644)
		if err != nil {
			return "", 0, err
		}
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
		if err == nil {
			f.Close()
			return "", 0, nil
		}
		data, readErr := io.ReadAll(f)
		f.Close()
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return "", 0, err
		} else if readErr != nil {
			return "", 0, readErr
		}
		if fields := strings.Fields(string(data)); len(fields) == 2 {
			pid, err := strconv.Atoi(fields[1])
			return fields[0], pid, err
		}
		time.Sleep(20 * time.Millisecond) // it is about to say
	}
	return "", 0, errors.New("another trib commit is starting in this checkout and doesn't get anywhere")
}

// stop ends the checks that are running, and waits until they are gone.
func (s steps) stop() error {
	for i := range 200 {
		_, pid, err := s.running()
		if err != nil || pid == 0 {
			return err
		}
		if i == 0 {
			syscall.Kill(pid, syscall.SIGTERM)
		}
		time.Sleep(50 * time.Millisecond)
	}
	return errors.New("the checks of an earlier trib commit don't stop")
}

// CheckStaged is the process that runs the checks. Its only output is the log.
func (t *Trib) CheckStaged(ctx context.Context, opts CommitOptions) error {
	at, err := t.repo.steps()
	if err != nil {
		return err
	}
	s, err := t.staging(opts)
	if err != nil {
		return err
	}
	lock, err := os.OpenFile(at.lock, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	defer lock.Close()
	for i := 0; ; i++ {
		// Whoever looks at the lock holds it for a moment.
		if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
			break
		} else if !errors.Is(err, syscall.EWOULDBLOCK) || i == 100 {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Someone may still be reading the last log, so this is another file.
	tmp := at.log + ".new"
	log, err := os.Create(tmp)
	if err != nil {
		return err
	}
	defer log.Close()
	out := json.NewEncoder(log)
	id := s.id(t.clean)
	if err := out.Encode(progress{ID: id}); err != nil {
		return err
	}
	if err := os.Rename(tmp, at.log); err != nil {
		return err
	}
	if err := lock.Truncate(0); err != nil {
		return err
	}
	if _, err := lock.WriteAt(fmt.Appendf(nil, "%s %d\n", id, os.Getpid()), 0); err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Minute):
			}
			if info, err := lock.Stat(); err == nil && time.Since(info.ModTime()) > abandoned {
				cancel()
			}
		}
	}()
	onFailure := func(check string, sure bool) { out.Encode(progress{Failed: check, Sure: sure}) }
	trailers, err := t.checkStaged(ctx, s, logged{out}, onFailure)
	last := progress{Done: true, Trailers: trailers}
	if errors.Is(err, ErrChecksFailed) {
		last.Broken = true
	} else if err != nil {
		last.Error = err.Error()
	}
	return out.Encode(last)
}

// logged writes to the log what is meant for the screen. An encoder makes one write per
// line, and runChecks prints and reports failures under one lock.
type logged struct{ out *json.Encoder }

func (l logged) Write(p []byte) (int, error) { return len(p), l.out.Encode(progress{Text: string(p)}) }

// CommitInSteps is Commit with the checks in another process, which start makes. It
// returns as soon as a check has failed, or after limit if that isn't 0.
func (t *Trib) CommitInSteps(ctx context.Context, opts CommitOptions, gitArgs []string, limit time.Duration, start func() *exec.Cmd) error {
	s, err := t.staging(opts)
	if err != nil {
		return err
	}
	at, err := t.repo.steps()
	if err != nil {
		return err
	}
	id := s.id(t.clean)
	now, _, err := at.running()
	if err != nil {
		return err
	}
	again := now == id
	if now != "" && now != id {
		fmt.Fprintln(t.out, "the staged files changed, so the checks of the ones before are stopped")
		if err := at.stop(); err != nil {
			return err
		}
	}
	if now == "" {
		// They may have finished while nobody was waiting.
		_, again = at.finished(id)
	}
	var predictions map[string]prediction
	if !again {
		os.Remove(at.log)
		os.Remove(at.log + ".shadow")
		cmd := start()
		cmd.Dir = t.repo.Dir
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Start(); err != nil {
			fmt.Fprintf(t.out, "couldn't start the checks by themselves, so they stop if this does: %v\n", err)
			return t.Commit(ctx, opts, gitArgs)
		}
		go cmd.Wait()
		// The checks have begun, so looking for conflicts holds nothing up.
		if opts.Target != "" {
			predictions = t.warnBeforeCommit(ctx, s, opts.Target, opts.Shadow)
			if len(predictions) > 0 {
				at.savePredictions(id, opts.Target, predictions)
			}
		}
	}
	if opts.Target != "" {
		defer t.listen(ctx, opts.Target)()
	}
	interrupted := make(chan os.Signal, 1)
	signal.Notify(interrupted, os.Interrupt)
	defer signal.Stop(interrupted)
	if limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	last, err := t.follow(ctx, at, id, again)
	if err != nil {
		if ctx.Err() == nil {
			return err
		}
		select {
		case <-interrupted:
			// Someone doesn't want them. Anything else that stops this may be a limit on
			// how long a command can take.
			if now, _, _ := at.running(); now == id {
				at.stop()
			}
			return errors.New("stopped the checks, so nothing was committed; those that passed won't run again for the same files")
		case <-time.After(50 * time.Millisecond):
		}
		fmt.Fprintln(t.out, "stopped waiting, but the checks go on; to wait for them and commit, run the same command again")
		return ErrChecking
	}
	if !last.Done && last.Sure {
		fmt.Fprintf(t.out, "%s failed, so nothing was committed. Run the same command again to see how the other checks do\n", last.Failed)
		return ErrChecksFailed
	} else if !last.Done {
		fmt.Fprintf(t.out, "%s failed, so nothing was committed yet. trib goes on by itself: it runs that again, and if it fails again, also without your change. If you see what is wrong, mend it. If not, run the same command again to hear whether your change is why\n", last.Failed)
		return ErrChecksFailed
	}
	os.Remove(at.log)
	switch {
	case last.Broken:
		return ErrChecksFailed
	case last.Error != "":
		return errors.New(last.Error)
	}
	if opts.Shadow {
		if again {
			predictions = at.loadPredictions(id, opts.Target)
		}
		last.Trailers = appendPredictions(last.Trailers, predictions)
	}
	return t.commitStaged(s, last.Trailers, gitArgs)
}

// finished returns how the checks with that id ended, if nobody has heard yet.
func (s steps) finished(id string) (last progress, ok bool) {
	data, err := os.ReadFile(s.log)
	if err != nil {
		return last, false
	}
	first, _, _ := strings.Cut(string(data), "\n")
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	var head progress
	if json.Unmarshal([]byte(first), &head) != nil || head.ID != id {
		return last, false
	}
	return last, json.Unmarshal([]byte(lines[len(lines)-1]), &last) == nil && last.Done
}

// follow prints the log with that id until it ends, and returns its last line. Unless
// it is read again, it stops at the first failure.
func (t *Trib) follow(ctx context.Context, at steps, id string, again bool) (last progress, err error) {
	var log *os.File
	var lines *bufio.Reader
	defer func() {
		if log != nil {
			log.Close()
		}
	}()
	var part []byte // of a line that isn't complete yet
	var failed []string
	sure := map[string]bool{}
	var since time.Time
	gone, began, looked := false, time.Now(), time.Now()
	for {
		if log == nil {
			if f, err := os.Open(at.log); err == nil {
				r := bufio.NewReader(f)
				line, _ := r.ReadBytes('\n')
				var head progress
				if json.Unmarshal(line, &head) == nil && head.ID == id {
					log, lines = f, r
				} else {
					f.Close()
				}
			}
		}
		for log != nil {
			line, err := lines.ReadBytes('\n')
			part = append(part, line...)
			if err != nil {
				break
			}
			var p progress
			if err := json.Unmarshal(part, &p); err != nil {
				return last, fmt.Errorf("reading %s: %w", at.log, err)
			}
			part = nil
			fmt.Fprint(t.out, p.Text)
			if p.Done {
				return p, nil
			}
			if p.Failed != "" && !again {
				if len(failed) == 0 {
					since = time.Now()
				}
				if !slices.Contains(failed, p.Failed) {
					failed = append(failed, p.Failed)
				}
				sure[p.Failed] = p.Sure
			}
		}
		// The rest may be about to end too.
		if len(failed) > 0 && time.Since(since) > time.Second {
			all := !slices.ContainsFunc(failed, func(check string) bool { return !sure[check] })
			return progress{Failed: strings.Join(failed, ", "), Sure: all}, nil
		}
		if gone {
			return last, errors.New("the checks stopped without an answer; run it again to go on with the rest")
		}
		if time.Since(looked) > 2*time.Second {
			looked = time.Now()
			os.Chtimes(at.lock, looked, looked) // someone is waiting
			now, _, err := at.running()
			if err != nil {
				return last, err
			}
			// It may just have written its last line, or still be starting.
			gone = now != id && (log != nil || time.Since(began) > 30*time.Second)
		}
		select {
		case <-ctx.Done():
			return last, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}
