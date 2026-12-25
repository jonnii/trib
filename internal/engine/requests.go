package engine

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/internal/git"
	"github.com/jonnii/trib/internal/protocol"
)

// Each request ref points at a disposable commit whose sole parent is the
// submitted tip. Only the parent goes into the merge.

// RequestID distinguishes separate handovers of the same commit.
type RequestID string

// id identifies an attempt, even when the same work is handed over again.
// Older clients pushed the request itself as the tip of the branch.
func (q Request) id() RequestID {
	if q.marker != "" {
		return RequestID(q.marker)
	}
	return RequestID(q.SHA)
}

type marker struct {
	id, head, title string
	branch          string // the work it hands over
	name            string // what the request is called, mostly the same
	ref             string // where the remote has it
	when            time.Time
	by              Makers
	stack           *adapter.StackPlan // what it says about a stack, if it lands a whole one
	first           *First             // what it says about its priority
}

// stackTrailer has the stack that a request lands at once, for whoever checks or shows it.
const stackTrailer = "Trib-Stack"

// branchTrailer names the branch that a request is for if its own name says more. That is
// for work which is handed over while something else from its branch is in line.
const branchTrailer = "Trib-Branch"

// markers lists the requests to land on a branch, newest first.
func (r Repo) markers(target string) ([]marker, error) {
	refs, branches := protocol.RequestPrefix(target), protocol.Branches+protocol.RequestBranchPrefix(target)
	// It asks for the whole text, because git mixes up the trailers if a format has several.
	out, err := r.git("for-each-ref", "--sort=-committerdate", "--format=%(refname)%00%(objectname)%00%(parent)%00%(committerdate:iso-strict)%00%(contents:subject)%00%(contents:body)%01", refs, branches)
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
		m := marker{id: f[1], head: f[2], title: f[4], ref: f[0], when: readPlace(f[5], when), first: readFirst(f[5], when),
			by: readMakers(said(f[5], agentTrailer), said(f[5], personTrailer))}
		if branch, ok := strings.CutPrefix(f[0], branches); ok {
			m.name, m.ref = branch, "refs/heads/"+strings.TrimPrefix(f[0], protocol.Branches)
		} else {
			m.name = strings.TrimPrefix(f[0], refs)
		}
		m.branch = m.name
		if of := said(f[5], branchTrailer); len(of) > 0 {
			m.branch = of[0]
		}
		var plan adapter.StackPlan
		if stack := said(f[5], stackTrailer); len(stack) > 0 && adapter.Read([]byte(stack[0]), &plan) == nil {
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
	remote, err := r.ref(protocol.Branches + branch)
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
	if err := r.readReport(protocol.Queue+target, &rep); err != nil {
		return m, false, err
	}
	return m, verdict(rep.Returned, RequestID(m.id)) == nil, nil
}

// leavesInLine says whether the worker leaves work in line while its branch goes on.
func (r Repo) leavesInLine(target string) (bool, error) {
	var w Worker
	err := r.readReport(protocol.Workers+target, &w)
	return slices.Contains(w.Capabilities, goesOn), err
}

// understood says which kinds of requests the worker knows.
func (r Repo) understood(target string) (refs, branches bool, err error) {
	name := protocol.Queue + target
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
	if err := r.readReport(protocol.Workers+target, &w); err != nil {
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
	_, err = r.git("update-ref", "-m", "trib land", git.Branch(branch).String(), remote, head)
	return remote, err
}

// A submission names the work and where it should land. Base can be a
// tracking ref or the commit currently deployed for a hotfix.
type submission struct {
	Head           git.CommitID
	Base           git.Revision
	Branch, Target git.BranchName
	Title          string
	Warn           bool // about conflicts, before handing it over
	Anew           bool // even if it is in line, because the trailers are new
}

// submit returns the tip to watch, which includes the request commit
// when talking to a legacy watcher.
func (t *Trib) submit(ctx context.Context, s submission, trailers ...string) (string, error) {
	head, ref := string(s.Head), string(s.Base)
	branch, target, title := string(s.Branch), string(s.Target), s.Title
	if landed, err := t.repo.contains(ref, head); err != nil || landed {
		return head, err
	}
	remote, err := t.repo.ref(protocol.Branches + branch)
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
	var keep []marker
	if work[0].asks != target { // which covers all below it, see tipsFor
		if keep, err = t.repo.staysInLine(target, branch, head, ref); err != nil {
			return head, err
		}
	}
	for _, m := range keep {
		if title == "" && m.head == work[i].sha {
			return m.head, nil // what came after it only says something about the work
		}
	}
	m, pending, err := t.repo.pending(target, branch, work)
	if err != nil {
		return head, err
	}
	if pending && title == "" && !s.Anew {
		// A legacy trailer can be present locally before its first push.
		if m.id == head && remote != head {
			err = t.repo.pushTip(ctx, s.Branch, git.CommitID(head))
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
	if s.Warn {
		t.warnOfConflicts(ctx, target, ref, head, branch)
	}
	// The checked client can advance before the machine running watch.
	// Only use the old protocol for an existing, pre-upgrade queue.
	refs, branches, err := t.repo.understood(target)
	if err != nil {
		return "", err
	}
	if !refs {
		fmt.Fprintln(t.out, "the worker predates request refs, using an empty Trib-Land commit")
		return t.submitCommit(ctx, head, s.Branch, target, title)
	}
	name := branch
	if m.head == head && m.ref != "" {
		name = m.name
	} else if slices.ContainsFunc(keep, func(m marker) bool { return m.name == branch }) {
		name = earlierName(branch, head)
	}
	if name != branch {
		trailers = append(trailers, branchTrailer+": "+branch+"\n")
	}
	// A retry in the same second must not inherit the previous verdict.
	id, err := t.repo.emptyCommit(ctx, head, t.by.message(fmt.Sprintf("%s\n\nSubmitted: %d\n%s", title, time.Now().UnixNano(), strings.Join(trailers, ""))))
	if err != nil {
		return "", err
	}
	// Hosts that only accept branches use a different local mirror.
	type destination struct {
		local  string
		remote git.Ref
	}
	own := protocol.RequestPrefix(target) + name
	places := []destination{{own, git.Ref(own)}}
	if branches {
		name := protocol.RequestBranchPrefix(target) + name
		places = append(places, destination{protocol.Branches + name, git.Branch(name)})
	}
	for _, place := range places {
		old, readErr := t.repo.ref(place.local)
		if readErr != nil {
			return "", readErr
		}
		tx := git.Transaction{
			{Mode: git.FastForward, Ref: s.Branch.Ref(), New: head},
			{Ref: place.remote, Old: old, New: id},
		}
		pushErr := t.repo.commands().Push(ctx, remoteName, tx)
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
		id, commitErr := t.submitCommit(ctx, head, s.Branch, target, title)
		if commitErr != nil {
			return "", err
		}
		fmt.Fprintln(t.out, "could not push a request from here, so used an empty Trib-Land commit")
		return id, nil
	}
	fmt.Fprintf(t.out, "handed over %s, to land on %s\n", branch, target)
	return head, nil
}

func (r Repo) pushTip(ctx context.Context, branch git.BranchName, head git.CommitID) error {
	tx := git.Transaction{{Mode: git.FastForward, Ref: branch.Ref(), New: string(head)}}
	return r.commands().Push(ctx, remoteName, tx)
}

// submitCommit hands work over with an empty commit on its branch.
func (t *Trib) submitCommit(ctx context.Context, head string, branch git.BranchName, target, title string) (string, error) {
	id, err := t.repo.emptyCommit(ctx, head, t.by.message(fmt.Sprintf("%s\n\n%s: %s\n", title, requestTrailer, target)))
	if err != nil {
		return "", err
	}
	if err = t.repo.pushTip(ctx, branch, git.CommitID(id)); err != nil {
		return "", err
	}
	_, err = t.repo.git("update-ref", "-m", "trib land", branch.Ref().String(), id, head)
	return id, err
}

func (r Repo) emptyCommit(ctx context.Context, head, message string) (string, error) {
	return r.commands().Input(ctx, message, "-c", "commit.gpgSign=false", "commit-tree", head+"^{tree}", "-p", head)
}

// Keep a scan together so the queue and its dependency graph use the
// same tips, even if another fetch completes between the two reads.
type queueScan struct {
	tips     []tip
	requests []Request
	stale    []marker
}

// scan matches requests only to unmerged branch tips. A push or deletion
// withdraws the request, even if no client was there to clear its ref.
func (r Repo) scan(target, head string) (queueScan, error) {
	defer r.lockRefs()()
	tips, err := r.tips(head)
	if err != nil {
		return queueScan{}, err
	}
	markers, err := r.markers(target)
	if err != nil {
		return queueScan{}, err
	}
	if !isHotfixBranch(target) {
		tips, err = r.includeEarlier(target, head, tips, markers)
		if err != nil {
			return queueScan{}, err
		}
	}
	var found []Request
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
				return queueScan{}, err
			}
			if len(fixes) > 0 {
				hotfixes = append(hotfixes, Request{SHA: tip.sha, Branch: tip.branch, Author: tip.author, email: tip.email, Time: tip.time,
					Since: tip.time, State: QueueStateWaiting, mends: fixes, Title: r.hotfixTitle(tip.sha, fixes)})
			}
			continue
		}
		m, ok := requestFor(markers, cmp.Or(tip.of, tip.branch), tip.sha)
		q := Request{SHA: tip.sha, Branch: tip.branch, Of: tip.of, Author: tip.author, email: tip.email, Time: tip.time, Title: tip.title, State: QueueStateWaiting}
		if ok {
			q.marker, q.markerRef, q.Time, q.Title = m.id, m.ref, m.when, m.title
			q.handedBy, q.asksFirst = m.by, m.first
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
	return queueScan{
		tips:     tips,
		requests: append(hotfixes, found...),
		stale:    slices.DeleteFunc(markers, func(m marker) bool { return used[m.ref] }),
	}, nil
}

func (r Repo) requests(target, head string) ([]Request, error) {
	scan, err := r.scan(target, head)
	return scan.requests, err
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
	want := map[git.Ref]git.CommitID{} // what refs have to hold
	below := map[string][]string{}     // what branches need to have, below what came later
	for _, q := range work {
		if q.reverts != "" || len(q.restores) > 0 {
			continue
		}
		if q.consolidated() || l.hotfix != "" {
			want[git.Branch(q.Branch)] = git.CommitID(q.SHA)
		} else {
			below[q.work()] = append(below[q.work()], q.SHA)
		}
		if q.consolidated() {
			for _, m := range q.plan.Members {
				want[git.Branch(m.Branch)] = git.CommitID(m.Commit)
			}
		}
		if q.marker != "" {
			ref := git.Ref(q.markerRef)
			want[ref] = git.CommitID(q.marker)
			deletes = append(deletes, git.RefUpdate{Ref: ref, Old: q.marker})
		}
	}
	refs := slices.Collect(maps.Keys(want))
	for branch := range below {
		refs = append(refs, git.Branch(branch))
	}
	now, err := l.repo.commands().RemoteRefs(ctx, remoteName, refs...)
	if err != nil {
		return nil, false, err
	}
	for ref, commit := range want {
		if now[ref] != commit {
			return deletes, true, nil
		}
	}
	for branch, shas := range below {
		if ok, err := l.stillHas(ctx, branch, string(now[git.Branch(branch)]), shas); err != nil || !ok {
			return deletes, !ok, err
		}
	}
	return deletes, false, nil
}

// stillHas says whether a branch has some work that was handed over from it, now that the
// remote has the branch at tip. That can be newer than what was last fetched, or empty.
func (l *lander) stillHas(ctx context.Context, branch, tip string, work []string) (bool, error) {
	for _, sha := range work {
		if sha == tip {
			continue
		}
		if known, err := l.repo.ref(protocol.Branches + branch); err != nil {
			return false, err
		} else if tip == "" {
			return false, nil
		} else if known != tip {
			if err := l.repo.fetch(ctx, l.branch); err != nil {
				return false, err
			}
		}
		head, err := l.repo.newest(l.branch)
		if err != nil {
			return false, err
		}
		if on, err := l.repo.wentOn(branch, sha, tip, head); err != nil || !on {
			return false, err
		}
	}
	return true, nil
}
