package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jonnii/trib/internal/git"
	"github.com/jonnii/trib/internal/protocol"
)

// Work that somebody puts first is tried before all other work, and without it. What
// conflicts with it waits, so that the others have to sort that out. It still needs its
// checks and approvals.

const (
	// firstTrailer is in a request that goes first, with who asked for that. In one that
	// doesn't go first any more, it is notFirst.
	firstTrailer = "Trib-First"
	// firstReasonTrailer says why.
	firstReasonTrailer = "Trib-First-Reason"
	// placeTrailer is when work was handed over, if this request only changes its priority.
	placeTrailer = "Trib-Place"

	notFirst = "-"

	// firstCapability is what a worker says if it knows about this.
	firstCapability = "priorities"

	// keepsWaiting is how long other work waits for a change that was put first but can't be
	// tried, because it was handed back or needs an approval.
	keepsWaiting = time.Hour
)

// First says that work goes before all other.
type First struct {
	By    string    `json:"by"`
	Why   string    `json:"why,omitempty"`
	Time  time.Time `json:"time"`
	Title string    `json:"title,omitempty"`
	// For is the branch that was put first, if this one only goes first because it is below.
	For string `json:"for,omitempty"`
	// Away is since when it can't be tried.
	Away *time.Time `json:"away,omitempty"`
}

func (f First) String() string {
	why := ""
	if f.Why != "" {
		why = ": " + f.Why
	}
	if f.For != "" {
		return fmt.Sprintf("goes first, because %s builds on it, which %s put first%s", f.For, f.By, why)
	}
	return "put first by " + f.By + why
}

// Way is what some work makes way for.
type Way struct {
	Branch string `json:"branch"`
	Title  string `json:"title,omitempty"`
}

// readFirst reads what the text of a request says about its priority. It is nil if that
// says nothing, and has no name if it was taken back.
func readFirst(text string, asked time.Time) *First {
	by := said(text, firstTrailer)
	if len(by) == 0 {
		return nil
	}
	f := &First{Time: asked, Why: strings.Join(said(text, firstReasonTrailer), " ")}
	if by[0] != notFirst {
		f.By = cmp.Or(by[0], "somebody")
	}
	return f
}

// readPlace returns when the work in a request was handed over.
func readPlace(text string, asked time.Time) time.Time {
	if at := said(text, placeTrailer); len(at) > 0 {
		if when, err := time.Parse(time.RFC3339, at[0]); err == nil && when.Before(asked) {
			return when
		}
	}
	return asked
}

// prioritized returns the branches that were put first. That lasts until they land, are
// dropped or deleted, or somebody takes it back. Handing them over again doesn't end it.
func (rep *QueueReport) prioritized(u *unlanded, requests []Request) map[string]First {
	found := map[string]First{}
	for branch, f := range rep.First {
		if u.tips[branch] == "" { // what was handed over before a branch went on, and has changed since
			if of := earlierOf(branch); u.tips[of] != "" {
				if _, ok := rep.First[of]; !ok {
					branch = of
				}
			}
		}
		if tip := u.tips[branch]; tip != "" && u.commits[tip].drops != branch {
			found[branch] = f
		}
	}
	for _, q := range requests {
		switch was, ok := found[q.Branch]; {
		case q.asksFirst == nil:
		case q.asksFirst.By == "":
			maps.DeleteFunc(found, func(branch string, f First) bool {
				return u.branchOf(branch) == q.work() && !f.Time.After(q.asksFirst.Time)
			})
		case !ok || q.asksFirst.Time.After(was.Time):
			f := *q.asksFirst
			f.Title = q.Title
			found[q.Branch] = f
		}
	}
	return rep.passOn(found, requests)
}

// passOn lets the oldest work of a branch that is still in line go first, if somebody put
// the branch first and it went on since. What comes on top later isn't meant. If that work
// was handed back, what its branch has on top may well have the fix, so that goes first.
func (rep *QueueReport) passOn(found map[string]First, requests []Request) map[string]First {
	asked := map[string]bool{} // by themselves
	for _, q := range requests {
		asked[q.Branch] = q.asksFirst != nil && q.asksFirst.By != ""
	}
	for _, q := range inPlace(requests, nil) {
		if q.Of == "" {
			continue
		}
		if verdict(rep.Returned, q.id()) != nil {
			if f, ok := found[q.Branch]; ok {
				if _, already := found[q.Of]; !already {
					found[q.Of] = f
				}
				delete(found, q.Branch)
			}
			continue
		}
		if f, ok := found[q.Of]; ok && !asked[q.Of] {
			if _, already := found[q.Branch]; !already {
				found[q.Branch] = f
			}
			delete(found, q.Of)
		}
	}
	return found
}

// inLine puts requests in the order in which they are tried, and says which go first. Those
// include what the ones that were put first build on. Hotfixes still come before them.
func (rep *QueueReport) inLine(u *unlanded, requests []Request) ([]Request, map[string]First) {
	first := rep.prioritized(u, requests)
	for _, branch := range slices.Sorted(maps.Keys(first)) {
		f := first[branch]
		if f.For != "" {
			continue
		}
		f.For, f.Away = branch, nil
		below := map[string]bool{}
		for _, q := range requests {
			below[q.Branch] = q.Branch != branch && u.has(u.tips[branch], q.Branch)
		}
		// A branch that changed after others were built on it isn't in their commits.
		at := Request{Branch: branch, SHA: u.tips[branch]}
		for range len(u.tips) {
			parent := u.behind(at, rep.Stacks, rep.Stacks != nil)
			if parent == "" || parent == branch {
				break
			}
			below[parent] = true
			at = Request{Branch: parent, SHA: u.tips[parent]}
		}
		for parent, ok := range below {
			if _, already := first[parent]; ok && !already {
				first[parent] = f
			}
		}
	}
	rank := func(q Request) int {
		if len(q.mends) > 0 {
			return 0
		}
		if _, ok := first[q.Branch]; ok {
			return 1
		}
		return 2
	}
	ordered := inPlace(requests, rep.Places)
	slices.SortStableFunc(ordered, func(a, b Request) int {
		if c := cmp.Compare(rank(a), rank(b)); c != 0 || rank(a) != 1 {
			return c
		}
		return first[a.Branch].Time.Compare(first[b.Branch].Time)
	})
	return u.inOrder(ordered), first
}

// line is inLine for the machine that lands the work, which remembers who goes first.
func (l *lander) line(u *unlanded, requests []Request) []Request {
	ordered, first := l.report.inLine(u, requests)
	l.first = first
	put := l.report.prioritized(u, requests)
	now := time.Now()
	for branch, f := range put {
		ready := false
		for _, q := range requests {
			if q.Branch != branch {
				continue
			}
			ready = !l.report.blocked(q)
			if v := verdict(l.report.Behind, q.id()); v != nil && v.BlockedBy != "" {
				_, ready = first[v.BlockedBy] // which is on its way
			}
		}
		if ready {
			f.Away = nil
		} else if f.Away == nil {
			f.Away = &now
		}
		put[branch] = f
	}
	if len(put) == 0 {
		put = nil
	}
	l.report.First = put
	l.report.MadeWay = slices.DeleteFunc(slices.Clone(l.report.MadeWay), func(v Verdict) bool {
		return !slices.ContainsFunc(requests, func(q Request) bool { return q.id() == v.Request })
	})
	return ordered
}

// makesWay holds work that conflicts with what goes first.
func (l *lander) makesWay(u *unlanded, head string, q Request) (*Verdict, error) {
	if _, ok := l.first[q.Branch]; ok || len(q.mends) > 0 {
		return nil, nil
	}
	for _, branch := range slices.Sorted(maps.Keys(l.report.First)) {
		f, tip := l.report.First[branch], u.tips[branch]
		if tip == "" || u.has(q.SHA, branch) || f.Away != nil && time.Since(*f.Away) > keepsWaiting {
			continue
		}
		key := tip + q.SHA
		files, known := l.clashes[key]
		if !known {
			var err error
			if files, err = l.repo.clash(head, tip, q.SHA); err != nil {
				return nil, err
			}
			if l.clashes == nil || len(l.clashes) > 10000 {
				l.clashes = map[string][]string{}
			}
			l.clashes[key] = files
		}
		if len(files) == 0 {
			continue
		}
		way := Verdict{Request: q.id(), Time: time.Now(), BlockedBy: branch, Why: f.Title}
		if i := slices.IndexFunc(l.report.MadeWay, func(v Verdict) bool { return v.Request == way.Request }); i < 0 {
			l.report.MadeWay = append(slices.Clone(l.report.MadeWay), way)
		} else if l.report.MadeWay[i].BlockedBy != branch {
			l.report.MadeWay = slices.Clone(l.report.MadeWay)
			l.report.MadeWay[i] = way
		}
		return &Verdict{BlockedBy: branch, Why: fmt.Sprintf("it makes way for %s, which %s put first, and conflicts with it in %s",
			branch, f.By, strings.Join(files, ", "))}, nil
	}
	return nil, nil
}

// clash returns the files in which two pieces of work conflict with each other. Where only
// one of them is at odds with the branch, that isn't the other's fault.
func (r Repo) clash(head, one, other string) ([]string, error) {
	out, err := r.git("merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", one, other)
	if err == nil {
		return nil, nil
	}
	if exitCode(err) != 1 {
		if _, none := r.git("merge-base", one, other); exitCode(none) == 1 {
			return nil, nil // they share no history, which landing them says
		}
		return nil, err
	}
	_, names, _ := strings.Cut(out, "\x00")
	files := slices.DeleteFunc(strings.Split(names, "\x00"), func(name string) bool { return name == "" })
	for _, tip := range []string{one, other} {
		out, err := r.git("diff", "--name-only", "--no-renames", "-z", head+"..."+tip)
		if err != nil {
			return nil, err
		}
		own := strings.Split(out, "\x00")
		files = slices.DeleteFunc(files, func(name string) bool { return !slices.Contains(own, name) })
	}
	return files, nil
}

// choose returns the work to try next. What goes first is tried without the rest, whose
// failures would only hold it up.
func (l *lander) choose(head string, waiting []Request) []Request {
	var lead []Request
	if len(waiting) > 0 && !waiting[0].special() {
		for _, q := range waiting {
			if _, ok := l.first[q.Branch]; ok {
				lead = append(lead, q)
			}
		}
	}
	if len(lead) == 0 {
		return l.batch.choose(head, waiting)
	}
	if work := l.batch.choose(head, lead); len(work) > 0 {
		return work
	}
	return batchPolicy{limit: l.batch.limit}.choose(head, lead) // the search for a culprit is among others
}

// firstWithout is what was put first and isn't among work that landed.
func (r *QueueReport) firstWithout(work []Request) map[string]First {
	left := map[string]First{}
	for branch, f := range r.First {
		if !slices.ContainsFunc(work, func(q Request) bool { return q.Branch == branch || q.Branch == earlierOf(branch) }) {
			left[branch] = f
		}
	}
	if len(left) == 0 {
		return nil
	}
	return left
}

// special says whether trib made this work itself, or it brings a hotfix to the branch.
func (q Request) special() bool {
	return q.reverts != "" || len(q.restores) > 0 || len(q.mends) > 0
}

// giveWay returns a context for the checks of some work. It ends early if somebody puts
// other work first that conflicts with this, since landing this would only make that harder
// to land. The returned function stops looking, and says for which branch it ended.
func (l *lander) giveWay(ctx context.Context, head string, work []Request) (checks context.Context, stop func() string) {
	checks, cancel := context.WithCancel(ctx)
	if l.hotfix != "" || slices.ContainsFunc(work, Request.special) {
		return checks, func() string { cancel(); return "" }
	}
	known := map[string]bool{} // the others were there when this was chosen
	for id := range l.about {
		known[string(id)] = true
	}
	mine := slices.DeleteFunc(slices.Clone(work), func(q Request) bool { _, ok := l.first[q.Branch]; return ok })
	done, first := make(chan struct{}), ""
	go func() {
		defer close(done)
		for len(mine) > 0 {
			select {
			case <-checks.Done():
				return
			case <-time.After(overtakeEvery):
			}
			if !l.repo.fetchedWithin(overtakeEvery) && l.repo.fetch(checks, l.branch) != nil {
				continue // the landing runs into the same thing
			}
			markers, err := l.repo.markers(l.branch)
			if err != nil {
				continue
			}
			for _, m := range markers {
				if m.first == nil || m.first.By == "" || known[m.id] {
					continue
				}
				known[m.id] = true
				for _, q := range mine {
					if files, err := l.repo.clash(head, m.head, q.SHA); err == nil && len(files) > 0 {
						first = m.branch
						cancel()
						return
					}
				}
			}
		}
	}()
	return checks, func() string {
		cancel()
		<-done
		return first
	}
}

// Priority is what somebody wants of a change in the queue.
type Priority struct {
	By, Why string
	Undo    bool
}

// Prioritize puts a branch before all other work, and hands it over if it is the current
// one and wasn't yet. Without a name, it is about the current branch.
func (t *Trib) Prioritize(ctx context.Context, target, branch string, p Priority) error {
	current, _ := t.repo.commands().CurrentBranch(ctx)
	if branch = cmp.Or(branch, current); branch == "" {
		return errors.New("not on a branch; name the one that should go first")
	}
	if branch == target {
		return fmt.Errorf("%s is what work lands on; name the branch that should go first", target)
	}
	ref, shared, err := t.sync(ctx, target)
	if err != nil {
		return err
	}
	if !shared {
		return fmt.Errorf("landing needs a remote named %s", remoteName)
	}
	var w Worker
	if err := t.repo.readReport(protocol.Workers+target, &w); err != nil {
		return err
	}
	if !w.Updated.IsZero() && !slices.Contains(w.Capabilities, firstCapability) {
		return errors.New("the trib watch that lands work here doesn't know priorities yet, so update that first")
	}
	// Someone else's branch counts as it was pushed.
	head, err := t.repo.ref(protocol.Branches + branch)
	if err != nil {
		return err
	}
	if branch == current {
		if head, err = t.repo.commit("HEAD"); err != nil {
			return err
		}
	} else if head == "" {
		return fmt.Errorf("%s has no branch %s", remoteName, branch)
	}
	if landed, err := t.repo.contains(ref, head); err != nil {
		return err
	} else if landed {
		fmt.Fprintf(t.out, "%s is already on %s\n", branch, target)
		return nil
	}
	work, err := t.repo.work(ref, head)
	if err != nil {
		return err
	}
	m, _, err := t.repo.pending(target, branch, work)
	if err != nil {
		return err
	}
	if m.head != head && (branch != current || p.Undo) {
		return fmt.Errorf("%s isn't handed over as it is now; run trib land there first", branch)
	}
	if err := t.checkLanding(head, ref, target); err != nil {
		return err
	}
	var rep QueueReport
	if err := t.repo.readReport(protocol.Queue+target, &rep); err != nil {
		return err
	}
	q := Request{SHA: m.head, marker: m.id}
	if rep.applyVerdict(&q); m.id != "" && q.State == "checking" && !p.Undo {
		// Asking again would take it out of that.
		fmt.Fprintf(t.out, "%s is being checked already, and lands next if that passes; if it doesn't, run this again\n", branch)
		return nil
	}
	oneLine := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	by := cmp.Or(oneLine(p.By), t.by.Person)
	if by == "" {
		name, _ := t.repo.git("config", "user.name")
		by = cmp.Or(oneLine(name), "somebody")
	}
	if p.Undo {
		by = notFirst
	}
	trailers := []string{firstTrailer + ": " + by + "\n"}
	if why := oneLine(p.Why); why != "" {
		trailers = append(trailers, firstReasonTrailer+": "+why+"\n")
	}
	if m.head == head && !m.when.IsZero() {
		trailers = append(trailers, placeTrailer+": "+m.when.Format(time.RFC3339)+"\n")
	}
	if m.stack != nil {
		trailer, err := stackOnRequest(*m.stack)
		if err != nil {
			return err
		}
		trailers = append(trailers, trailer)
	}
	if _, err := t.submit(ctx, submission{
		Head: git.CommitID(head), Base: git.Revision(ref),
		Branch: git.BranchName(branch), Target: git.BranchName(target), Title: m.title,
	}, trailers...); err != nil {
		return err
	}
	if p.Undo {
		fmt.Fprintf(t.out, "%s doesn't go first any more, and is back in its old place\n", branch)
		return nil
	}
	fmt.Fprintf(t.out, "%s goes first, until it lands; its checks and approvals still count\n"+
		"what conflicts with it waits, and trib prioritize -undo %s takes it back\n", branch, branch)
	return nil
}
