package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Work is handed over by putting an empty commit with this trailer on the end of
// its branch. So handing over takes nothing but a push to that branch, and pushing
// anything on top takes it back. The trailer names the branch to land on.
const requestTrailer = "Trib-Land"

// landedTrailer is in the merge that landed some work. It says which request that
// was and how long it waited.
const landedTrailer = "Trib-Landed"

const (
	// branchRefs is where trib keeps its copy of the remote's branches, so that
	// it leaves the ones people see alone.
	branchRefs = "refs/trib/branches/"
	// queueRefs holds one QueueReport for each branch that work lands on.
	queueRefs = "refs/trib/queue/"
)

var errReturned = errors.New("the work was handed back")

// Request is work that was handed over and hasn't landed.
type Request struct {
	SHA    string    `json:"sha"`
	Branch string    `json:"branch"`
	Title  string    `json:"title"`
	Author string    `json:"author"`
	Time   time.Time `json:"time"` // when it was handed over
	// State is waiting, checking or returned. Returned work is no longer in line.
	State string    `json:"state"`
	Since time.Time `json:"since"`            // when that state began
	Why   string    `json:"why,omitempty"`    // what has to change before it can land
	Log   string    `json:"output,omitempty"` // the end of what the failing checks printed

	email   string
	reverts string // the commit that this takes out again, if trib made it to do that
}

// Landing is work that landed.
type Landing struct {
	Commit  string    `json:"commit"`
	Request string    `json:"request"`
	Branch  string    `json:"branch"`
	Title   string    `json:"title"`
	Time    time.Time `json:"time"`
	Waited  float64   `json:"waited"` // seconds since it was handed over, checks included
}

// Queue is the work on its way to a branch.
type Queue struct {
	Requests []Request `json:"requests"`        // in the order they land
	Landed   []Landing `json:"landed"`          // newest first
	Error    string    `json:"error,omitempty"` // why nothing can land
}

// QueueReport is what the machine landing work last said about it. Work is known
// by its request, so handing it over again starts afresh.
type QueueReport struct {
	Checking *Verdict  `json:"checking,omitempty"`
	Returned []Verdict `json:"returned,omitempty"`
	Error    string    `json:"error,omitempty"`
}

type Verdict struct {
	Request string    `json:"request"`
	Time    time.Time `json:"time"`
	Why     string    `json:"why,omitempty"`
	Log     string    `json:"output,omitempty"`
}

// requests lists the work handed over to a branch that head doesn't have yet,
// oldest first.
func (r Repo) requests(branch, head string) ([]Request, error) {
	out, err := r.git("for-each-ref", "--no-merged="+head, "--sort=refname", "--sort=committerdate",
		"--format=%(objectname)%00%(refname)%00%(committerdate:iso-strict)%00%(authorname)%00%(authoremail:trim)%00"+
			"%(contents:trailers:key="+requestTrailer+",valueonly,separator=%x2C)%00%(contents:subject)", branchRefs)
	if err != nil {
		return nil, err
	}
	var found []Request
	for line := range strings.Lines(out) {
		f := strings.SplitN(strings.TrimSuffix(line, "\n"), "\x00", 7)
		if len(f) != 7 {
			return nil, fmt.Errorf("unexpected output from git for-each-ref: %q", line)
		}
		// Two branches can end in the same request, but it is still one piece of work.
		if f[5] != branch || slices.ContainsFunc(found, func(q Request) bool { return q.SHA == f[0] }) {
			continue
		}
		when, err := time.Parse(time.RFC3339, f[2])
		if err != nil {
			return nil, err
		}
		found = append(found, Request{SHA: f[0], Branch: strings.TrimPrefix(f[1], branchRefs), Time: when,
			Author: f[3], email: f[4], Title: f[6], State: "waiting", Since: when})
	}
	return found, nil
}

// landings lists what recently landed on a branch, newest first.
func (r Repo) landings(ref string, n int) ([]Landing, error) {
	out, err := r.git("log", "--first-parent", fmt.Sprint("--max-count=", n), "--grep=^"+landedTrailer+": ", "-z",
		"--format=%H%n%cI%n%(trailers:key="+landedTrailer+",valueonly,separator=%x2C)%n%b", ref)
	if err != nil || out == "" {
		return nil, err
	}
	var found []Landing
	for entry := range strings.SplitSeq(strings.TrimSuffix(out, "\x00"), "\x00") {
		f := strings.SplitN(entry, "\n", 4)
		if len(f) != 4 {
			return nil, fmt.Errorf("unexpected output from git log: %q", entry)
		}
		l := Landing{Commit: f[0]}
		l.Time, _ = time.Parse(time.RFC3339, f[1])
		l.Title, _, _ = strings.Cut(f[3], "\n")
		for i, field := range strings.Fields(f[2]) {
			name, value, _ := strings.Cut(field, "=")
			switch {
			case i == 0:
				l.Branch = field
			case name == "request":
				l.Request = value
			case name == "waited":
				waited, _ := time.ParseDuration(value)
				l.Waited = waited.Seconds()
			}
		}
		if l.Request != "" {
			found = append(found, l)
		}
	}
	return found, nil
}

// queue combines what the branches ask for with what the lander said about it.
func (t *Trib) queue(branch, head string) (*Queue, error) {
	requests, err := t.repo.requests(branch, head)
	if err != nil {
		return nil, err
	}
	landed, err := t.repo.landings(head, keepTimings)
	if err != nil {
		return nil, err
	}
	var rep QueueReport
	if err := t.repo.readReport(queueRefs+branch, &rep); err != nil {
		return nil, err
	}
	for i := range requests {
		q := &requests[i]
		if v := rep.returned(q.SHA); v != nil {
			q.State, q.Since, q.Why, q.Log = "returned", v.Time, v.Why, v.Log
		} else if rep.Checking != nil && rep.Checking.Request == q.SHA {
			q.State, q.Since = "checking", rep.Checking.Time
		}
	}
	return &Queue{Requests: requests, Landed: landed, Error: rep.Error}, nil
}

func (r *QueueReport) returned(request string) *Verdict {
	i := slices.IndexFunc(r.Returned, func(v Verdict) bool { return v.Request == request })
	if i < 0 {
		return nil
	}
	return &r.Returned[i]
}

// lander lands work on one branch, one piece at a time.
type lander struct {
	*Trib
	branch, stage string
	later         followers // they find commits to revert too
	report        QueueReport
	loaded        bool
	published     string // the report the remote has
}

// next lands the oldest work in the queue, or hands it back. It reports whether
// it dealt with any, in which case there may be more.
func (l *lander) next(ctx context.Context, ref string) (busy bool, err error) {
	if !l.loaded {
		// Remember what an earlier process handed back. If its report can't be
		// read, the worst that happens is that the work is tried again.
		l.repo.readReport(queueRefs+l.branch, &l.report)
		data, _ := json.Marshal(l.report)
		l.loaded, l.published = true, string(data)
	}
	busy, err = l.step(ctx, ref)
	l.report.Checking, l.report.Error = nil, ""
	if ctx.Err() != nil {
		// Interrupted, so take back the claim that something is being checked.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
	} else if err != nil {
		l.report.Error = err.Error()
	}
	return busy, errors.Join(err, l.publish(ctx))
}

func (l *lander) step(ctx context.Context, ref string) (busy bool, err error) {
	head, err := l.repo.commit(ref)
	if err != nil {
		return false, err
	}
	if busy, err := l.revert(ctx, ref, head); busy || err != nil {
		return busy, err
	}
	requests, err := l.repo.requests(l.branch, head)
	if err != nil {
		return false, err
	}
	// Forget work that has landed, or that has been changed since.
	l.report.Returned = slices.DeleteFunc(l.report.Returned, func(v Verdict) bool {
		return !slices.ContainsFunc(requests, func(q Request) bool { return q.SHA == v.Request })
	})
	i := slices.IndexFunc(requests, func(q Request) bool { return l.report.returned(q.SHA) == nil })
	if i < 0 {
		return false, nil
	}
	q := requests[i]
	fmt.Fprintf(l.out, "landing %s from %s: %s\n", short(q.SHA), q.Branch, q.Title)
	why, output, err := l.land(ctx, head, q)
	if err != nil {
		return false, err
	}
	if why != "" {
		fmt.Fprintf(l.out, "handed back %s: %s\n", short(q.SHA), why)
		l.report.Returned = append(l.report.Returned, Verdict{q.SHA, time.Now(), why, output})
	}
	return true, nil
}

// land merges one piece of work into the branch, if the result passes the stage's
// checks. If the work itself has to change first, it returns why.
func (l *lander) land(ctx context.Context, head string, q Request) (why, output string, err error) {
	tree, why, err := l.repo.merge(head, q.SHA, l.branch)
	if err != nil || why != "" {
		return why, "", err
	}
	config, err := l.repo.config(tree)
	if err != nil {
		return err.Error(), "", nil
	}
	stage, err := config.stage(l.stage)
	if err != nil {
		return err.Error(), "", nil
	}
	if stage.Environment != "" {
		return "", "", fmt.Errorf("%s checks what is running, so it can't check work before it lands", stage.Name)
	}
	candidate, err := l.repo.commitLanding(tree, head, q, nil)
	if err != nil {
		return "", "", err
	}
	p, err := l.planCommit(candidate, config, stage)
	if err != nil {
		return "", "", err
	}
	if slices.ContainsFunc(p.checks, func(c plannedCheck) bool { return c.evidence == "" }) {
		l.report.Checking = &Verdict{Request: q.SHA, Time: time.Now()}
		if err := l.publish(ctx); err != nil {
			return "", "", err
		}
	}
	trailers, err := l.runChecks(ctx, candidate, p.checks, nil)
	var f *failure
	if errors.As(err, &f) {
		// A revert has already got its own check to pass. If others were failing
		// before it, they have their own culprits.
		if q.reverts == "" || !l.broken(head, f.checks) {
			why, err := l.explain(ctx, head, f.checks)
			return why, tail(f.output), err
		}
	} else if err != nil {
		return "", "", err
	}
	landing, err := l.repo.commitLanding(tree, head, q, trailers)
	if err != nil {
		return "", "", err
	}
	// This isn't forced, so it can only add to the branch.
	ref := "refs/heads/" + l.branch
	unlock := l.repo.lockRefs()
	_, pushErr := l.repo.remoteGit(ctx, "push", "--quiet", "--no-verify", remoteName, landing+":"+ref)
	unlock()
	if pushErr != nil {
		if err := l.repo.fetch(ctx, l.branch); err != nil {
			return "", "", errors.Join(pushErr, err)
		}
		now, err := l.repo.commit(remoteName + "/" + l.branch)
		if err != nil {
			return "", "", err
		}
		if now == head {
			return "", "", pushErr // the branch didn't move, so that isn't the reason
		}
		fmt.Fprintf(l.out, "%s moved in the meantime, trying again\n", l.branch)
		return "", "", nil
	}
	fmt.Fprintf(l.out, "landed %s on %s as %s\n", short(q.SHA), l.branch, short(landing))
	defer l.repo.lockRefs()()
	_, err = l.repo.git("update-ref", "refs/remotes/"+remoteName+"/"+l.branch, landing)
	return "", "", err
}

// explain says why failing checks stop some work from landing. When a branch is
// already broken, that isn't the fault of the work that comes next.
func (l *lander) explain(ctx context.Context, head string, failed []plannedCheck) (string, error) {
	var names, before []string
	config, err := l.repo.config(head)
	if err != nil {
		config = &Config{} // then the work is what brought the checks
	}
	p := &plan{}
	if err == nil {
		stage, err := config.stage(l.stage)
		if err == nil {
			p, err = l.planCommit(head, config, stage)
		}
		if err != nil {
			p = &plan{}
		}
	}
	for _, c := range failed {
		names = append(names, c.name)
		distrusted := l.live.distrusts(c.name)
		if config.Checks[c.name] != c.command || p.tagged == head && !distrusted {
			continue
		}
		if !distrusted && slices.ContainsFunc(p.checks, func(b plannedCheck) bool {
			return b.command == c.command && (b.evidence != "" || l.passed[b.key] > 0)
		}) {
			continue
		}
		res, err := l.backend.Run(ctx, Job{Check: c.name, Command: c.command, Commit: head}, discard{})
		if err != nil {
			return "", err
		}
		if !res.Passed {
			before = append(before, c.name)
		}
	}
	why := fmt.Sprintf("%s failed once merged with %s at %s", strings.Join(names, ", "), l.branch, short(head))
	if len(before) > 0 {
		why += fmt.Sprintf(", where %s fails without this work too", strings.Join(before, ", "))
	}
	return why, nil
}

// publish shares the report if it changed.
func (l *lander) publish(ctx context.Context) error {
	data, err := json.Marshal(l.report)
	if err != nil {
		return err
	}
	if string(data) == l.published {
		return nil
	}
	if err := l.repo.publish(ctx, queueRefs+l.branch, string(data), true); err != nil {
		return err
	}
	l.published = string(data)
	return nil
}

// merge returns the files that result from merging work into head, without
// touching any checkout, or why they can't be merged.
func (r Repo) merge(head, work, branch string) (tree, why string, err error) {
	if _, err := r.git("merge-base", head, work); exitCode(err) == 1 {
		return "", "it shares no history with " + branch, nil
	} else if err != nil {
		return "", "", err
	}
	out, err := r.git("merge-tree", "--write-tree", "--name-only", "--no-messages", head, work)
	tree, conflicts, _ := strings.Cut(out, "\n")
	if exitCode(err) == 1 {
		return "", fmt.Sprintf("conflicts with %s at %s in %s", branch, short(head),
			strings.ReplaceAll(conflicts, "\n", ", ")), nil
	}
	return tree, "", err
}

func exitCode(err error) int {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	return 0
}

// commitLanding makes the merge that lands some work. It has the work's author.
func (r Repo) commitLanding(tree, head string, q Request, trailers []string) (string, error) {
	waited := max(0, time.Since(q.Time))
	message := fmt.Sprintf("Land %s\n\n%s\n\n%s: %s request=%s waited=%s\n", q.Branch, q.Title,
		landedTrailer, q.Branch, q.SHA, waited.Round(time.Second))
	if q.reverts != "" {
		message += revertTrailer + ": " + q.reverts + "\n"
	}
	for _, tr := range trailers {
		if tr != "" {
			message += tr + "\n"
		}
	}
	author, email := q.Author, q.email
	if author == "" || email == "" {
		author, email = "trib", "trib@localhost"
	}
	return r.gitInput(context.Background(), message, "-c", "commit.gpgSign=false",
		"-c", "author.name="+author, "-c", "author.email="+email,
		"-c", "committer.name=trib", "-c", "committer.email=trib@localhost",
		"commit-tree", tree, "-p", head, "-p", q.SHA)
}

// tail keeps the end of a check's output, which is where most tools say what went
// wrong. The rest is in the log of whatever ran it.
func tail(output string) string {
	const most = 8 << 10
	if len(output) > most {
		output = "[...]\n" + output[len(output)-most:]
	}
	return strings.ToValidUTF8(output, "?")
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// Land hands over the current branch, to be merged into the target branch by
// whichever machine runs `trib watch -land`, and waits for the answer. Running it
// again carries on waiting, unless the work was handed back: then it tries again.
func (t *Trib) Land(ctx context.Context, target, title string, wait bool, every time.Duration) error {
	branch, err := t.repo.git("symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return errors.New("not on a branch, so there is nothing to hand over; make one with git switch -c")
	}
	if branch == target {
		return fmt.Errorf("already on %s; move your commits to a branch with git switch -c, then run trib land there", target)
	}
	ref, shared, err := t.sync(ctx, target)
	if err != nil {
		return err
	}
	if !shared {
		return fmt.Errorf("landing needs a remote named %s", remoteName)
	}
	if dirty, err := t.repo.git("status", "--porcelain", "--untracked-files=no"); err != nil {
		return err
	} else if dirty != "" {
		fmt.Fprintln(t.out, "note: uncommitted changes stay behind")
	}
	head, err := t.repo.commit("HEAD")
	if err != nil {
		return err
	}
	if merge, err := t.repo.lost(head, ref); err != nil {
		return err
	} else if merge != "" {
		return fmt.Errorf("work on this branch broke %s and was reverted in %s, so landing it again would leave that work out\n"+
			"bring it back with: git merge %s && git revert %s\nthen fix it and run trib land again", target, short(merge), ref, short(merge)+"^2")
	}
	request, err := t.request(ctx, head, ref, target, title)
	if err != nil {
		return err
	}
	if request != "" {
		if _, err := t.repo.remoteGit(ctx, "push", "--quiet", "--no-verify", remoteName, request+":refs/heads/"+branch); err != nil {
			return err
		}
		if request != head {
			// It has the same files, so the checkout and staged files still fit.
			if _, err := t.repo.git("update-ref", "-m", "trib land", "refs/heads/"+branch, request, head); err != nil {
				return err
			}
			fmt.Fprintf(t.out, "handed over %s, to land on %s\n", branch, target)
		}
		head = request
	}
	if !wait {
		return nil
	}
	return t.await(ctx, target, branch, head, every)
}

// request returns the commit that asks for head to land. That is head itself if it
// is already waiting, and empty if head has landed.
func (t *Trib) request(ctx context.Context, head, ref, target, title string) (string, error) {
	if landed, err := t.repo.contains(ref, head); err != nil || landed {
		return "", err
	}
	message, err := t.repo.git("log", "-1", "--format=%(trailers:key="+requestTrailer+",valueonly,separator=%x2C)%n%s", head)
	if err != nil {
		return "", err
	}
	asks, subject, _ := strings.Cut(message, "\n")
	if asks == target && title == "" {
		var rep QueueReport
		if err := t.repo.readReport(queueRefs+target, &rep); err != nil {
			return "", err
		}
		if rep.returned(head) == nil {
			return head, nil
		}
	}
	if title == "" {
		title = subject
	}
	title = strings.Join(strings.Fields(title), " ")
	return t.repo.gitInput(ctx, fmt.Sprintf("%s\n\n%s: %s\n", title, requestTrailer, target),
		"-c", "commit.gpgSign=false", "commit-tree", head+"^{tree}", "-p", head)
}

// contains says whether a branch already has a commit.
func (r Repo) contains(ref, commit string) (bool, error) {
	_, err := r.git("merge-base", "--is-ancestor", commit, ref)
	if exitCode(err) == 1 {
		return false, nil
	}
	return err == nil, err
}

// await waits until a request lands or is handed back.
func (t *Trib) await(ctx context.Context, target, branch, request string, every time.Duration) error {
	started, said, hinted := time.Now(), "", false
	say := func(line string) {
		if line != said {
			fmt.Fprintln(t.out, line)
			said = line
		}
	}
	for {
		if err := t.repo.fetch(ctx, target); err != nil {
			if ctx.Err() == nil {
				say("can't reach " + remoteName + ", trying again")
			}
		} else if done, err := t.answer(target, branch, request, say); done || err != nil {
			return err
		} else if !hinted && time.Since(started) > time.Minute && said == nextInLine {
			fmt.Fprintln(t.out, "still waiting, is trib watch -land running somewhere?")
			hinted = true
		}
		select {
		case <-ctx.Done():
			fmt.Fprintln(t.out, "stopped waiting, but the work is still in line")
			return ctx.Err()
		case <-time.After(every):
		}
	}
}

const nextInLine = "next in line"

// answer looks at how a request is doing. It is done once the work has landed or
// was handed back.
func (t *Trib) answer(target, branch, request string, say func(string)) (done bool, err error) {
	head, err := t.repo.commit(remoteName + "/" + target)
	if err != nil {
		return false, err
	}
	if landed, err := t.repo.contains(head, request); err != nil {
		return false, err
	} else if landed {
		return true, t.sayLanded(target, head, request)
	}
	q, err := t.queue(target, head)
	if err != nil {
		return false, err
	}
	ahead, mine := 0, (*Request)(nil)
	for i := range q.Requests {
		if q.Requests[i].SHA == request {
			mine = &q.Requests[i]
			break
		}
		if q.Requests[i].State != "returned" {
			ahead++
		}
	}
	switch {
	case mine == nil:
		return false, fmt.Errorf("%s changed on %s after it was handed over, so it won't land; run trib land again", branch, remoteName)
	case mine.State == "returned":
		fmt.Fprintf(t.out, "handed back: %s\n", mine.Why)
		if mine.Log != "" {
			fmt.Fprintf(t.out, "\n%s\n\n", strings.TrimSpace(mine.Log))
		}
		fmt.Fprintf(t.out, "To try again, fix it on %s and run trib land. %s/%s is up to date here if you need to merge it.\n", branch, remoteName, target)
		return true, errReturned
	case q.Error != "":
		say("nothing can land right now: " + q.Error)
	case mine.State == "checking":
		say("checking it merged with " + target)
	case ahead > 0:
		say("waiting behind " + strconv.Itoa(ahead) + " more")
	default:
		say(nextInLine)
	}
	return false, nil
}

func (t *Trib) sayLanded(target, head, request string) error {
	landed, err := t.repo.landings(head, keepTimings)
	if err != nil {
		return err
	}
	for _, l := range landed {
		if l.Request == request {
			fmt.Fprintf(t.out, "landed on %s as %s, %s after it was handed over\n", target, short(l.Commit), seconds(l.Waited))
			return nil
		}
	}
	fmt.Fprintf(t.out, "already on %s\n", target)
	return nil
}

func seconds(s float64) string {
	return round(time.Duration(s * float64(time.Second))).String()
}

// sayQueue prints the work on its way to a branch.
func (t *Trib) sayQueue(q *Queue) {
	if q == nil || len(q.Requests)+len(q.Landed) == 0 && q.Error == "" {
		return
	}
	fmt.Fprint(t.out, "\nqueue: ")
	if waiting := q.waiting(); waiting > 0 {
		fmt.Fprintf(t.out, "%d waiting to land", waiting)
	} else {
		fmt.Fprint(t.out, "empty")
	}
	if len(q.Landed) > 0 {
		fmt.Fprintf(t.out, ", last landed %s after %s", short(q.Landed[0].Commit), seconds(q.Landed[0].Waited))
	}
	fmt.Fprintln(t.out)
	if q.Error != "" {
		fmt.Fprintf(t.out, "  nothing can land: %s\n", q.Error)
	}
	for _, r := range q.Requests {
		fmt.Fprintf(t.out, "  %-8s %s (%s)\n", r.State, r.Title, r.Branch)
		if r.Why != "" {
			fmt.Fprintf(t.out, "           %s\n", r.Why)
		}
	}
}

func (q *Queue) waiting() (n int) {
	for _, r := range q.Requests {
		if r.State != "returned" {
			n++
		}
	}
	return n
}
