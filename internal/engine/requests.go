package engine

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Each request ref points at a disposable commit whose sole parent is the
// submitted tip. Only the parent goes into the merge. Escape slashes so a
// target like release/next cannot overlap requests for release.
const requestRefs = tribRefs + "requests/"

func requestPrefix(target string) string { return requestRefs + url.PathEscape(target) + "/" }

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
	when            time.Time
}

func (r Repo) markers(target string) (map[string]marker, error) {
	prefix := requestPrefix(target)
	out, err := r.git("for-each-ref", "--format=%(refname)%00%(objectname)%00%(parent)%00%(committerdate:iso-strict)%00%(contents:subject)", prefix)
	if err != nil {
		return nil, err
	}
	found := make(map[string]marker)
	for line := range strings.Lines(out) {
		f := strings.SplitN(strings.TrimSuffix(line, "\n"), "\x00", 5)
		if len(f) != 5 || !isID(f[2]) {
			continue
		}
		when, err := time.Parse(time.RFC3339, f[3])
		if err != nil {
			return nil, err
		}
		found[strings.TrimPrefix(f[0], prefix)] = marker{f[1], f[2], f[4], when}
	}
	return found, nil
}

// pending also recognizes requests from clients that used a trailer on the branch.
func (r Repo) pending(target, branch string, work []workCommit) (marker, bool, error) {
	markers, err := r.markers(target)
	if err != nil {
		return marker{}, false, err
	}
	m := markers[branch]
	tip := work[0]
	remote, err := r.ref(branchRefs + branch)
	if err != nil {
		return marker{}, false, err
	}
	if m.head != tip.sha || remote != tip.sha {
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

func (r Repo) legacyQueue(target string) (bool, error) {
	name := queueRefs + target
	if id, err := r.ref(name); err != nil || id == "" {
		return false, err
	}
	var rep QueueReport
	err := r.readReport(name, &rep)
	return !rep.RequestRefs, err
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

func (t *Trib) submit(ctx context.Context, head, ref, branch, target, title string) (string, error) {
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
			_, err = t.repo.remoteGit(ctx, "push", "--quiet", "--no-verify", remoteName, head+":refs/heads/"+branch)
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
	legacy, err := t.repo.legacyQueue(target)
	if err != nil {
		return "", err
	}
	if legacy {
		fmt.Fprintln(t.out, "the worker predates request refs, using an empty Trib-Land commit")
		return t.submitCommit(ctx, head, branch, target, title)
	}
	// A retry in the same second must not inherit the previous verdict.
	id, err := t.repo.emptyCommit(ctx, head, fmt.Sprintf("%s\n\nSubmitted: %d\n", title, time.Now().UnixNano()))
	if err != nil {
		return "", err
	}
	name := requestPrefix(target) + branch
	old, err := t.repo.ref(name)
	if err != nil {
		return "", err
	}
	_, err = t.repo.remoteGit(ctx, "push", "--quiet", "--no-verify", "--atomic", "--force-with-lease="+name+":"+old, remoteName, head+":refs/heads/"+branch, id+":"+name)
	if err != nil {
		if ctx.Err() != nil || strings.Contains(err.Error(), "stale info") {
			return "", err // someone else handed it over in the meantime
		}
		// Some machines may push branches and nothing else.
		id, commitErr := t.submitCommit(ctx, head, branch, target, title)
		if commitErr != nil {
			return "", err
		}
		fmt.Fprintln(t.out, "could not push a request ref from here, so used an empty Trib-Land commit")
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
	if _, err = t.repo.remoteGit(ctx, "push", "--quiet", "--no-verify", remoteName, id+":refs/heads/"+branch); err != nil {
		return "", err
	}
	_, err = t.repo.git("update-ref", "-m", "trib land", "refs/heads/"+branch, id, head)
	return id, err
}

func (r Repo) emptyCommit(ctx context.Context, head, message string) (string, error) {
	return r.gitInput(ctx, message, "-c", "commit.gpgSign=false", "commit-tree", head+"^{tree}", "-p", head)
}

// scan matches requests only to unmerged branch tips. A push or deletion
// withdraws the request, even if no client was there to clear its ref.
func (r Repo) scan(target, head string) ([]Request, map[string]marker, error) {
	defer r.lockRefs()()
	tips, err := r.tips(head)
	if err != nil {
		return nil, nil, err
	}
	markers, err := r.markers(target)
	if err != nil {
		return nil, nil, err
	}
	var found []Request
	for _, tip := range tips {
		m := markers[tip.branch]
		q := Request{SHA: tip.sha, Branch: tip.branch, Author: tip.author, email: tip.email, Time: tip.time, Title: tip.title, State: "waiting"}
		if m.head == tip.sha {
			q.marker, q.Time, q.Title = m.id, m.when, m.title
			delete(markers, tip.branch)
		} else if tip.lands != target {
			continue
		}
		q.Since = q.Time
		if !contains(found, q.SHA) {
			found = append(found, q)
		}
	}
	slices.SortStableFunc(found, func(a, b Request) int { return a.Time.Compare(b.Time) })
	return found, markers, nil
}

func (r Repo) requests(target, head string) ([]Request, error) {
	found, _, err := r.scan(target, head)
	return found, err
}

// Clean up withdrawn or independently merged work. A concurrent resubmission
// wins the lease. Any leftover refs will be retried on the next pass.
func (l *lander) cleanRequests(ctx context.Context, stale map[string]marker) {
	if len(stale) == 0 {
		return
	}
	args := []string{"push", "--quiet", "--no-verify"}
	var deletes []string
	for branch, m := range stale {
		name := requestPrefix(l.branch) + branch
		args = append(args, "--force-with-lease="+name+":"+m.id)
		deletes = append(deletes, ":"+name)
	}
	args = append(args, remoteName)
	if _, err := l.repo.remoteGit(ctx, append(args, deletes...)...); err != nil {
		fmt.Fprintf(l.out, "could not clean up old landing requests: %v\n", err)
	}
}

// Recheck the source tips after running checks. Consume the exact request
// refs in the same atomic push as the merge, so replacing one stops the batch.
func (l *lander) guardRequests(ctx context.Context, work []Request) (leases, deletes []string, changed bool, err error) {
	want := map[string]string{}
	for _, q := range work {
		if q.reverts != "" || len(q.restores) > 0 {
			continue
		}
		want["refs/heads/"+q.Branch] = q.SHA
		if q.marker != "" {
			name := requestPrefix(l.branch) + q.Branch
			want[name] = q.marker
			leases = append(leases, "--force-with-lease="+name+":"+q.marker)
			deletes = append(deletes, ":"+name)
		}
	}
	if len(want) == 0 {
		return nil, nil, false, nil
	}
	args := []string{"ls-remote", "--refs", remoteName}
	for name := range want {
		args = append(args, name)
	}
	out, err := l.repo.remoteGit(ctx, args...)
	if err != nil {
		return nil, nil, false, err
	}
	for line := range strings.Lines(out) {
		id, name, _ := strings.Cut(strings.TrimSpace(line), "\t")
		if want[name] == id {
			delete(want, name)
		}
	}
	return leases, deletes, len(want) > 0, nil
}
