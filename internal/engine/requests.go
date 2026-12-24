package engine

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/internal/git"
)

// Each request ref points at a disposable commit whose sole parent is the
// submitted tip. Only the parent goes into the merge. Escape slashes so a
// target like release/next cannot overlap requests for release.
const requestRefs = tribRefs + "requests/"

// requestBranches is where the same goes for clients that may only push branches,
// as in some hosted agent environments. They are nobody's work.
const requestBranches = "trib/requests/"

func requestPrefix(target string) string { return requestRefs + url.PathEscape(target) + "/" }

func requestBranchPrefix(target string) string { return requestBranches + url.PathEscape(target) + "/" }

// requested is the branch that a push is about, which for a request is the one handed over.
func requested(pushed string) string {
	if rest, ok := strings.CutPrefix(pushed, requestBranches); ok {
		if _, branch, ok := strings.Cut(rest, "/"); ok {
			return branch
		}
	}
	return pushed
}

// id identifies an attempt, even when the same work is handed over again.
// Older clients pushed the request itself as the tip of the branch.
func (q Request) id() string {
	if q.marker != "" {
		return q.marker
	}
	return q.SHA
}

type marker struct {
	id, head, title string
	branch          string // the work it hands over
	ref             string // where the remote has it
	when            time.Time
	stack           *adapter.StackPlan // what it says about a stack, if it lands a whole one
}

// stackTrailer has the stack that a request lands at once, for whoever checks or shows it.
const stackTrailer = "Trib-Stack"

// markers lists the requests to land on a branch, newest first.
func (r Repo) markers(target string) ([]marker, error) {
	refs, branches := requestPrefix(target), branchRefs+requestBranchPrefix(target)
	out, err := r.git("for-each-ref", "--sort=-committerdate", "--format=%(refname)%00%(objectname)%00%(parent)%00%(committerdate:iso-strict)%00%(contents:subject)%00%(contents:trailers:key="+stackTrailer+",valueonly,separator=%0a)%01", refs, branches)
	if err != nil {
		return nil, err
	}
	var found []marker
	for entry := range strings.SplitSeq(out, "\x01") {
		f := strings.SplitN(strings.TrimPrefix(entry, "\n"), "\x00", 6)
		if len(f) != 6 || !isID(f[2]) {
			continue
		}
		when, err := time.Parse(time.RFC3339, f[3])
		if err != nil {
			return nil, err
		}
		m := marker{id: f[1], head: f[2], title: f[4], ref: f[0], when: when}
		if branch, ok := strings.CutPrefix(f[0], branches); ok {
			m.branch, m.ref = branch, "refs/heads/"+strings.TrimPrefix(f[0], branchRefs)
		} else {
			m.branch = strings.TrimPrefix(f[0], refs)
		}
		var plan adapter.StackPlan
		if f[5] != "" && adapter.Read([]byte(f[5]), &plan) == nil {
			m.stack = &plan
		}
		found = append(found, m)
	}
	return found, nil
}

// requestFor finds the newest request to land a commit as the tip of a branch.
func requestFor(markers []marker, branch, head string) (marker, bool) {
	i := slices.IndexFunc(markers, func(m marker) bool { return m.branch == branch && m.head == head })
	if i < 0 {
		return marker{}, false
	}
	return markers[i], true
}

// pending also recognizes requests from clients that used a trailer on the branch.
func (r Repo) pending(target, branch string, work []workCommit) (marker, bool, error) {
	markers, err := r.markers(target)
	if err != nil {
		return marker{}, false, err
	}
	tip := work[0]
	m, ok := requestFor(markers, branch, tip.sha)
	remote, err := r.ref(branchRefs + branch)
	if err != nil {
		return marker{}, false, err
	}
	if !ok || remote != tip.sha {
		if tip.asks != target {
			return m, false, nil
		}
		m = marker{id: tip.sha, head: tip.sha, title: tip.title}
	}
	var rep QueueReport
	if err := r.readReport(queueRefs+target, &rep); err != nil {
		return m, false, err
	}
	return m, verdict(rep.Returned, m.id) == nil, nil
}

// understood says which kinds of requests the worker knows.
func (r Repo) understood(target string) (refs, branches bool, err error) {
	name := queueRefs + target
	if id, err := r.ref(name); err != nil || id == "" {
		return true, true, err
	}
	var rep QueueReport
	if err := r.readReport(name, &rep); err != nil {
		return false, false, err
	}
	refs, branches = rep.RequestRefs, rep.RequestBranches
	// While an older worker makes way for this one, it can still write the report last.
	var w Worker
	if err := r.readReport(workerRefs+target, &w); err != nil {
		return false, false, err
	}
	return refs || slices.Contains(w.Capabilities, "request-refs"), branches || slices.Contains(w.Capabilities, "request-branches"), nil
}

// A legacy push can succeed even if its reply is lost. Only follow it
// locally if it is a single empty request on top of our work.
func (r Repo) recoverLegacy(branch, target, head, remote string) (string, error) {
	above, err := r.work(head, remote)
	if err != nil || len(above) != 1 || !above[0].empty || above[0].parents[0] != head || above[0].asks != target {
		return head, err
	}
	_, err = r.git("update-ref", "-m", "trib land", "refs/heads/"+branch, remote, head)
	return remote, err
}

func (t *Trib) submit(ctx context.Context, head, ref, branch, target, title string, trailers ...string) (string, error) {
	if landed, err := t.repo.contains(ref, head); err != nil || landed {
		return head, err
	}
	remote, err := t.repo.ref(branchRefs + branch)
	if err != nil {
		return "", err
	}
	if remote != "" && remote != head {
		head, err = t.repo.recoverLegacy(branch, target, head, remote)
		if err != nil {
			return "", err
		}
	}
	work, err := t.repo.work(ref, head)
	if err != nil {
		return head, err
	}
	i := slices.IndexFunc(work, func(c workCommit) bool { return !c.says() })
	if i < 0 {
		return "", fmt.Errorf("there is nothing on this branch to land yet; commit something first, or run trib drop if there won't be anything")
	}
	m, pending, err := t.repo.pending(target, branch, work)
	if err != nil {
		return head, err
	}
	if pending && title == "" {
		// A legacy trailer can be present locally before its first push.
		if m.id == head && remote != head {
			_, err = t.repo.commands().Remote(ctx, "push", "--quiet", "--no-verify", remoteName, head+":refs/heads/"+branch)
		}
		return head, err
	}
	if title == "" {
		if last, _ := announced(work, branch); m.head == head {
			title = m.title
		} else if last != nil {
			title = last.title
		} else {
			title = work[i].title
		}
	}
	title = strings.Join(strings.Fields(title), " ")
	// The checked client can advance before the machine running watch.
	// Only use the old protocol for an existing, pre-upgrade queue.
	refs, branches, err := t.repo.understood(target)
	if err != nil {
		return "", err
	}
	if !refs {
		fmt.Fprintln(t.out, "the worker predates request refs, using an empty Trib-Land commit")
		return t.submitCommit(ctx, head, branch, target, title)
	}
	// A retry in the same second must not inherit the previous verdict.
	id, err := t.repo.emptyCommit(ctx, head, fmt.Sprintf("%s\n\nSubmitted: %d\n%s", title, time.Now().UnixNano(), strings.Join(trailers, "")))
	if err != nil {
		return "", err
	}
	// Hosts that only accept branches use a different local mirror.
	type destination struct {
		local  string
		remote git.Ref
	}
	name := requestPrefix(target) + branch
	places := []destination{{name, git.Ref(name)}}
	if branches {
		name := requestBranchPrefix(target) + branch
		places = append(places, destination{branchRefs + name, git.Branch(name)})
	}
	for _, place := range places {
		old, readErr := t.repo.ref(place.local)
		if readErr != nil {
			return "", readErr
		}
		tx := git.Transaction{
			{Mode: git.FastForward, Ref: git.Branch(branch), New: head},
			{Ref: place.remote, Old: old, New: id},
		}
		_, pushErr := t.repo.commands().Remote(ctx, tx.PushArgs(remoteName)...)
		if pushErr == nil {
			err = nil
			break
		}
		if ctx.Err() != nil || strings.Contains(pushErr.Error(), "stale info") {
			return "", pushErr // someone else handed it over in the meantime
		}
		err = cmp.Or(err, pushErr)
	}
	if err != nil && isHotfixBranch(target) {
		return "", err // who lands those knows requests, and doesn't look for commits that ask
	}
	if err != nil {
		id, commitErr := t.submitCommit(ctx, head, branch, target, title)
		if commitErr != nil {
			return "", err
		}
		fmt.Fprintln(t.out, "could not push a request from here, so used an empty Trib-Land commit")
		return id, nil
	}
	fmt.Fprintf(t.out, "handed over %s, to land on %s\n", branch, target)
	return head, nil
}

// submitCommit hands work over with an empty commit on its branch.
func (t *Trib) submitCommit(ctx context.Context, head, branch, target, title string) (string, error) {
	id, err := t.repo.emptyCommit(ctx, head, fmt.Sprintf("%s\n\n%s: %s\n", title, requestTrailer, target))
	if err != nil {
		return "", err
	}
	if _, err = t.repo.commands().Remote(ctx, "push", "--quiet", "--no-verify", remoteName, id+":refs/heads/"+branch); err != nil {
		return "", err
	}
	_, err = t.repo.git("update-ref", "-m", "trib land", "refs/heads/"+branch, id, head)
	return id, err
}

func (r Repo) emptyCommit(ctx context.Context, head, message string) (string, error) {
	return r.commands().Input(ctx, message, "-c", "commit.gpgSign=false", "commit-tree", head+"^{tree}", "-p", head)
}

// scan matches requests only to unmerged branch tips. A push or deletion
// withdraws the request, even if no client was there to clear its ref.
func (r Repo) scan(target, head string) (found []Request, stale []marker, err error) {
	defer r.lockRefs()()
	tips, err := r.tips(head)
	if err != nil {
		return nil, nil, err
	}
	markers, err := r.markers(target)
	if err != nil {
		return nil, nil, err
	}
	used := map[string]bool{}
	var hotfixes []Request
	for _, tip := range tips {
		if isHotfixBranch(tip.branch) {
			// Every hotfix has to get to the main branch too, before anything else does.
			if isHotfixBranch(target) {
				continue
			}
			fixes, err := r.missing(tip.sha, head)
			if err != nil {
				return nil, nil, err
			}
			if len(fixes) > 0 {
				hotfixes = append(hotfixes, Request{SHA: tip.sha, Branch: tip.branch, Author: tip.author, email: tip.email, Time: tip.time,
					Since: tip.time, State: "waiting", mends: fixes, Title: r.hotfixTitle(tip.sha, fixes)})
			}
			continue
		}
		m, ok := requestFor(markers, tip.branch, tip.sha)
		q := Request{SHA: tip.sha, Branch: tip.branch, Author: tip.author, email: tip.email, Time: tip.time, Title: tip.title, State: "waiting"}
		if ok {
			q.marker, q.markerRef, q.Time, q.Title = m.id, m.ref, m.when, m.title
			q.plan, q.Combines = m.stack, m.stack != nil && m.stack.Combines
			used[m.ref] = true
		} else if tip.lands != target {
			continue
		}
		q.Since = q.Time
		if !contains(found, q.SHA) {
			found = append(found, q)
		}
	}
	slices.SortStableFunc(found, func(a, b Request) int { return a.Time.Compare(b.Time) })
	return append(hotfixes, found...), slices.DeleteFunc(markers, func(m marker) bool { return used[m.ref] }), nil
}

func (r Repo) requests(target, head string) ([]Request, error) {
	found, _, err := r.scan(target, head)
	return found, err
}

// Clean up withdrawn or independently merged work. A concurrent resubmission
// wins the lease. Any leftover refs will be retried on the next pass.
func (l *lander) cleanRequests(ctx context.Context, stale []marker) {
	if len(stale) == 0 {
		return
	}
	args := []string{"push", "--quiet", "--no-verify"}
	var deletes []string
	for _, m := range stale {
		args = append(args, "--force-with-lease="+m.ref+":"+m.id)
		deletes = append(deletes, ":"+m.ref)
	}
	args = append(args, remoteName)
	if _, err := l.repo.commands().Remote(ctx, append(args, deletes...)...); err != nil {
		fmt.Fprintf(l.out, "could not clean up old landing requests: %v\n", err)
	}
}

// Recheck the source tips after running checks. Consume the exact request
// refs in the same atomic push as the merge, so replacing one stops the batch.
func (l *lander) guardRequests(ctx context.Context, work []Request) (deletes git.Transaction, changed bool, err error) {
	want := map[string]string{}
	for _, q := range work {
		if q.reverts != "" || len(q.restores) > 0 {
			continue
		}
		want["refs/heads/"+q.Branch] = q.SHA
		if q.consolidated() {
			for _, m := range q.plan.Members {
				want["refs/heads/"+m.Branch] = m.Commit
			}
		}
		if q.marker != "" {
			want[q.markerRef] = q.marker
			deletes = append(deletes, git.RefUpdate{Ref: git.Ref(q.markerRef), Old: q.marker})
		}
	}
	if len(want) == 0 {
		return nil, false, nil
	}
	args := []string{"ls-remote", "--refs", remoteName}
	for name := range want {
		args = append(args, name)
	}
	out, err := l.repo.commands().Remote(ctx, args...)
	if err != nil {
		return nil, false, err
	}
	for line := range strings.Lines(out) {
		id, name, _ := strings.Cut(strings.TrimSpace(line), "\t")
		if want[name] == id {
			delete(want, name)
		}
	}
	return deletes, len(want) > 0, nil
}
