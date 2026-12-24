package engine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jonnii/trib/adapter"
)

type stackCandidate struct {
	stackRevision
	PR  int    `json:"pr"`
	URL string `json:"url"`
}

// localStack is what the machine that hands over a stack remembers about it, so that the same
// command goes on after an interruption, and can put everything back.
type localStack struct {
	Program  string            `json:"program"`  // the adapter that made it ready
	Plan     adapter.StackPlan `json:"plan"`     // what that said
	Prepared bool              `json:"prepared"` // or it may be in the middle of that
}

// candidate is the pull request with the whole stack, for a tool that makes one.
func (s localStack) candidate() stackCandidate {
	c := s.Plan.Combined
	return stackCandidate{stackRevision{c.Branch, c.Commit}, c.Number, c.URL}
}

// lands is what goes to the queue: that pull request, or the top of the stack.
func (s localStack) lands() adapter.StackMember {
	if s.Plan.Combined != nil {
		return *s.Plan.Combined
	}
	return s.Plan.Members[len(s.Plan.Members)-1]
}

// stackProgram is the adapter for stacks, or without one, the one for the forge's own stacks.
func (t *Trib) stackProgram(ref, target string) (string, error) {
	config, err := t.repo.config(ref)
	if err != nil {
		return "", err
	}
	name := config.Adapters.Stacks
	if name == "" {
		name = config.Adapters.Forge
	}
	if name == "" {
		return "", fmt.Errorf("landing a whole stack needs an adapter for stacks or for the forge on %s. Without one, land the branches one by one", target)
	}
	return "trib-stacks-" + name, nil
}

// LandStack hands over all of the current branch's stack, to land at once. The adapter for
// stacks says what is in it and gets it ready, on this machine and with the access of whoever
// runs this. What it says is only believed as far as the commits show it.
func (t *Trib) LandStack(ctx context.Context, target, title string, wait, preview, abort bool, limit, every time.Duration) error {
	branch, err := t.repo.commands().CurrentBranch(ctx)
	if err != nil || branch == target {
		return errors.New("run trib land --stack from the submitted stack tip")
	}
	ref, shared, err := t.sync(ctx, target)
	if err != nil {
		return err
	}
	if !shared {
		return errors.New("landing a stack needs origin")
	}
	tip, err := t.repo.commit("HEAD")
	if err != nil {
		return err
	}
	program, err := t.stackProgram(ref, target)
	if err != nil {
		return err
	}
	local := fmt.Sprintf("refs/trib/local-stack/%x", sha256.Sum256([]byte(target+"\x00"+branch)))
	var s localStack
	if err := t.repo.readReport(local, &s); err != nil {
		return err
	}
	known := s.Program != ""
	if known && !preview {
		landed := false
		if s.Prepared {
			if landed, err = t.repo.contains(ref, s.lands().Commit); err != nil {
				return err
			}
		}
		switch {
		case abort && landed:
			return errors.New("stack already landed, run trib land --stack to finish cleanup")
		case abort, landed:
			return t.finishStack(ctx, target, local, s, landed)
		}
	} else if abort {
		return errors.New("no locally prepared stack to withdraw on " + branch)
	}
	if !known || preview {
		s = localStack{Program: program}
		if s.Plan, err = t.prepareStack(ctx, program, target, branch, nil); err != nil {
			return err
		}
	}
	if top := s.Plan.Members[len(s.Plan.Members)-1]; top.Branch != branch || top.Commit != tip {
		if known && !preview {
			return errors.New("the stack tip changed; withdraw the old preparation with trib land --stack --abort")
		}
		return fmt.Errorf("the top of this stack is %s at %s, and here %s is at %s. Push it first, and run this from the top", top.Branch, short(top.Commit), branch, short(tip))
	}
	if !known || preview {
		for _, m := range s.Plan.Members {
			fmt.Fprintf(t.out, "  #%d %s at %s into %s\n", m.Number, m.Branch, short(m.Commit), m.Into)
		}
		t.sayNotes(s.Plan.Notes)
	}
	if err := t.checkMembers(s.Plan.Members); err != nil {
		return err
	}
	if err := t.stackMayLand(ref, target, s.Plan); err != nil {
		if preview {
			fmt.Fprintln(t.out, "not ready:", err)
			return nil
		}
		return err
	}
	if preview {
		return nil
	}
	if err := t.checkLanding(tip, ref, target); err != nil {
		return err
	}
	if !s.Prepared {
		if err := t.remember(ctx, local, s); err != nil {
			return err
		}
		done, err := t.prepareStack(ctx, s.Program, target, branch, &s.Plan)
		if err != nil {
			return fmt.Errorf("%w\nnothing was handed over; run this again to go on, or trib land --stack --abort to put things back", err)
		}
		if !slices.Equal(done.Members, s.Plan.Members) || s.Plan.Combines != (done.Combined != nil) {
			return errors.New("what is ready differs from the preview, so nothing was handed over; put it back with trib land --stack --abort")
		}
		s.Plan, s.Prepared = done, true
		t.sayNotes(done.Notes)
		if err := t.remember(ctx, local, s); err != nil {
			return err
		}
		if err := t.repo.fetch(ctx, target); err != nil {
			return err
		}
	}
	if s.Plan.Combines {
		err = t.handOverCombined(ctx, ref, target, title, s)
	} else {
		err = t.handOverMembers(ctx, ref, target, title, s.Plan.Members)
	}
	if err != nil {
		return err
	}
	if !wait {
		t.sayResume(target, s)
		return nil
	}
	return t.awaitStack(ctx, target, local, s, limit, every)
}

// stackTime is how long an adapter gets to change things. Nothing else waits for it.
const stackTime = 5 * time.Minute

func (t *Trib) prepareStack(ctx context.Context, program, target, branch string, plan *adapter.StackPlan) (answer adapter.StackPlan, err error) {
	err = t.repo.askSlowly(ctx, stackTime, program, adapter.PrepareRequest{Version: adapter.Version, Ask: "prepare",
		Remote: remoteName, Target: target, Branch: branch, Plan: plan}, &answer)
	if err != nil {
		err = fmt.Errorf("%s: %w", program, err)
	}
	return answer, err
}

func (t *Trib) sayNotes(notes []string) {
	for _, note := range notes {
		fmt.Fprintln(t.out, "note:", note)
	}
}

func (t *Trib) sayResume(target string, s localStack) {
	if s.Plan.Combined != nil {
		fmt.Fprintf(t.out, "resume from any clone with trib land --stack --resume %d -ref %s\n", s.Plan.Combined.Number, target)
		return
	}
	fmt.Fprintln(t.out, "run trib land --stack again here to go on, or with --abort to take the stack back")
}

func (t *Trib) remember(ctx context.Context, local string, s localStack) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return t.repo.publish(ctx, local, string(data), false)
}

// checkMembers makes sure that the remote has the members as the adapter says, and that each
// has all the work of the one below.
func (t *Trib) checkMembers(members []adapter.StackMember) error {
	for i, m := range members {
		if sha, err := t.repo.ref(branchRefs + m.Branch); err != nil {
			return err
		} else if sha != m.Commit {
			return fmt.Errorf("%s changed; run this again, after trib land --stack --abort if the stack was handed over before", m.Branch)
		}
		if i == 0 {
			continue
		}
		if ok, err := t.repo.contains(m.Commit, members[i-1].Commit); err != nil {
			return err
		} else if !ok {
			return fmt.Errorf("%s doesn't have all the commits of %s below it. Restack it, push and try again", m.Branch, members[i-1].Branch)
		}
	}
	return nil
}

// stackMayLand says what is in the way before a stack is made ready. A tool that makes one
// pull request of it can do so at any time, because that is what people can approve then.
// Otherwise making it ready takes the stack apart on the forge, so it has to be approved
// first. Whoever lands it looks at that again.
func (t *Trib) stackMayLand(ref, target string, plan adapter.StackPlan) error {
	config, err := t.repo.config(ref)
	if err != nil {
		return err
	}
	if plan.Combines {
		if config.Adapters.Forge == "" {
			return errors.New("stack landing needs a forge adapter on " + target)
		}
		worker := t.repo.workerStatus(target, nil)
		if worker == nil || worker.State == "quiet" || !slices.Contains(worker.Capabilities, stackCapability) {
			return fmt.Errorf("update trib watch -land and its forge adapter first: no active worker advertises %s", stackCapability)
		}
		return nil
	}
	if config.Adapters.Forge == "" {
		return nil // nothing here takes an approval
	}
	var rep QueueReport
	if err := t.repo.readReport(queueRefs+target, &rep); err != nil {
		return err
	}
	if rep.Pulls == nil {
		return errors.New("trib watch -land hasn't said yet which pull requests are approved")
	}
	if rep.Pulls.Error != "" {
		return fmt.Errorf("it isn't known which pull requests are approved, because trib can't ask %s: %s", rep.Pulls.From, rep.Pulls.Error)
	}
	var missing []string
	for _, m := range plan.Members {
		pull, err := t.repo.pull(rep.Pulls, m.Branch, m.Commit)
		if err != nil {
			return err
		}
		if pull == nil {
			missing = append(missing, fmt.Sprintf("trib watch -land hasn't seen pull request #%d yet: %s", m.Number, m.URL))
		} else if why := pull.why(); why != "" {
			missing = append(missing, why)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("every pull request in the stack has to be approved before it can land at once\n  %s", strings.Join(missing, "\n  "))
	}
	return nil
}

// membersTrailer names the members of a stack in the request to land its top, for whoever shows
// the queue. By then, the forge no longer has them in a stack.
const membersTrailer = "Trib-Stack"

// handOverMembers hands over the top of a stack, unless it is in line already.
func (t *Trib) handOverMembers(ctx context.Context, ref, target, title string, members []adapter.StackMember) error {
	top := members[len(members)-1]
	markers, err := t.repo.markers(target)
	if err != nil {
		return err
	}
	if m, ok := requestFor(markers, top.Branch, top.Commit); ok {
		var rep QueueReport
		if err := t.repo.readReport(queueRefs+target, &rep); err != nil {
			return err
		}
		if verdict(rep.Returned, m.id) == nil {
			return nil
		}
	}
	if title == "" {
		title = fmt.Sprintf("Land %s (%d pull requests)", top.Branch, len(members))
	}
	data, err := json.Marshal(members)
	if err != nil {
		return err
	}
	if _, err := t.submit(ctx, top.Commit, ref, top.Branch, target, title, membersTrailer+": "+string(data)+"\n"); err != nil {
		return err
	}
	fmt.Fprintf(t.out, "handed over %d pull requests to land on %s\n", len(members), target)
	return nil
}

// stackOf returns the stack that a request to land its top is about, as long as the pull
// requests are still the same. It is only for showing it: each of them needs an approval
// either way.
func (r Repo) stackOf(u *unlanded, pulls *Pulls, q Request) (*StackSummary, error) {
	if q.marker == "" || pulls == nil || pulls.Open[q.Branch].Number == 0 {
		return nil, nil
	}
	data, err := r.git("show", "-s", "--format=%(trailers:key="+membersTrailer+",valueonly)", q.marker)
	if err != nil {
		return nil, err
	}
	var members []adapter.StackMember
	if json.Unmarshal([]byte(data), &members) != nil {
		return nil, nil
	}
	found := &StackSummary{Approval: "individual"}
	for _, m := range members {
		pull, err := r.pull(pulls, m.Branch, m.Commit)
		if err != nil {
			return nil, err
		}
		if pull == nil || pull.Number != m.Number || u.tips[m.Branch] != m.Commit {
			return nil, nil
		}
		approved := pull.State == "approved"
		if !approved {
			found.Approval = "pending"
		}
		found.Members = append(found.Members, StackPull{stackMember{stackRevision{m.Branch, m.Commit}, m.Number, m.Into}, pull.Title, pull.URL, approved})
	}
	return found, nil
}

// handOverCombined hands over the pull request that a tool made of a stack, after checking
// that it is nothing else.
func (t *Trib) handOverCombined(ctx context.Context, ref, target, title string, s localStack) error {
	c := s.candidate()
	fmt.Fprintf(t.out, "Stackit PR #%d at %s: %s\n", c.PR, short(c.SHA), c.URL)
	p, err := t.repo.preparation(c.Branch, c.SHA, target, ref)
	if err != nil {
		return err
	}
	if !slices.EqualFunc(p.plan(), s.Plan.Members, func(a, b adapter.StackMember) bool { a.URL = b.URL; return a == b }) {
		return errors.New("prepared commit differs from what the adapter said")
	}
	if err := t.checkLanding(c.SHA, ref, target); err != nil {
		return err
	}
	if title == "" {
		title = fmt.Sprintf("Land Stackit PR #%d (%d pull requests)", c.PR, len(p.Members))
	}
	return t.submitStack(ctx, target, title, c)
}

// plan is what a preparation says is in the stack.
func (p preparation) plan() (members []adapter.StackMember) {
	for _, m := range p.Members {
		members = append(members, adapter.StackMember{Branch: m.Branch, Commit: m.SHA, Into: m.Base, Number: m.PR})
	}
	return members
}

func (t *Trib) awaitStack(ctx context.Context, target, local string, s localStack, limit, every time.Duration) error {
	waiting := ctx
	if limit > 0 {
		var cancel context.CancelFunc
		waiting, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	lands := s.lands()
	err := t.await(waiting, target, lands.Branch, lands.Commit, every)
	switch {
	case err == nil:
		return t.finishStack(ctx, target, local, s, true)
	case errors.Is(err, ErrWaiting):
		t.sayResume(target, s)
	case errors.Is(err, ErrReturned) && !s.Plan.Combines:
		// Mending it makes other commits, so people should see it as a stack again.
		if undo := t.finishStack(ctx, target, local, s, false); undo != nil {
			return errors.Join(err, undo)
		}
	}
	return err
}

// Only push a separate request. Never rewrite Stackit's pinned utility head.
func (t *Trib) submitStack(ctx context.Context, target, title string, c stackCandidate) error {
	remote, err := t.repo.ref(branchRefs + c.Branch)
	if err != nil {
		return err
	}
	if remote != c.SHA {
		return errors.New("the Stackit utility branch has changed or disappeared")
	}
	markers, err := t.repo.markers(target)
	if err != nil {
		return err
	}
	name := requestPrefix(target) + c.Branch
	old := ""
	if m, ok := requestFor(markers, c.Branch, c.SHA); ok {
		var rep QueueReport
		if err := t.repo.readReport(queueRefs+target, &rep); err != nil {
			return err
		}
		if verdict(rep.Returned, m.id) == nil {
			return nil
		}
		old = m.id
	}
	msg := fmt.Sprintf("%s\n\nSubmitted: %d\nTrib-Stackit-PR: %d\n", strings.Join(strings.Fields(title), " "), time.Now().UnixNano(), c.PR)
	id, err := t.repo.emptyCommit(ctx, c.SHA, msg)
	if err != nil {
		return err
	}
	if _, err = t.repo.commands().Remote(ctx, "push", "--quiet", "--no-verify", "--force-with-lease="+name+":"+old, remoteName, id+":"+name); err != nil {
		return err
	}
	fmt.Fprintf(t.out, "handed over Stackit PR #%d to land on %s\n", c.PR, target)
	return nil
}

// finishStack has the adapter tidy up. Unless the stack has landed, that takes it back.
func (t *Trib) finishStack(ctx context.Context, target, local string, s localStack, landed bool) error {
	lands := s.lands()
	if !landed && s.Prepared {
		markers, err := t.repo.markers(target)
		if err != nil {
			return err
		}
		for _, m := range markers {
			if m.branch != lands.Branch {
				continue
			}
			if m.head != lands.Commit {
				if s.Plan.Combines {
					return errors.New("the stack request has been replaced")
				}
				continue
			}
			if _, err := t.repo.commands().Remote(ctx, "push", "--quiet", "--no-verify", "--force-with-lease="+m.ref+":"+m.id, remoteName, ":"+m.ref); err != nil {
				if s.Plan.Combines {
					return err
				}
				// Not every client may delete that. Once the stack is back, it is held anyway.
				fmt.Fprintf(t.out, "note: couldn't withdraw it from the queue, where it now waits: %v\n", err)
			}
		}
	}
	what, how := fmt.Sprintf("stack of %d pull requests", len(s.Plan.Members)), "finalized"
	if s.Plan.Combined != nil {
		what = fmt.Sprintf("Stackit PR #%d", s.Plan.Combined.Number)
	}
	if !landed {
		how = "put back"
	}
	if s.Prepared || !s.Plan.Combines {
		var answer adapter.FinishAnswer
		if err := t.repo.askSlowly(ctx, stackTime, s.Program, adapter.FinishRequest{Version: adapter.Version, Ask: "finish",
			Remote: remoteName, Target: target, Landed: landed, Plan: s.Plan}, &answer); err != nil {
			return fmt.Errorf("the %s isn't %s yet, repeat the command: %s: %w", what, how, s.Program, err)
		}
		if answer.Why != "" {
			t.sayNotes([]string{answer.Why})
		}
	}
	fmt.Fprintf(t.out, "%s %s\n", what, how)
	if local == "" {
		return nil
	}
	_, err := t.repo.git("update-ref", "-d", local)
	return err
}

// ResumeStack follows an existing request or finalizes a landing. It never
// prepares, submits or withdraws work. GitHub retains refs/pull after closure.
func (t *Trib) ResumeStack(ctx context.Context, target string, pr int, limit, every time.Duration) error {
	if pr <= 0 {
		return errors.New("expected a positive consolidation PR number")
	}
	ref, shared, err := t.sync(ctx, target)
	if err != nil {
		return err
	}
	if !shared {
		return errors.New("stack recovery needs origin")
	}
	program, err := t.stackProgram(ref, target)
	if err != nil {
		return err
	}
	name := fmt.Sprintf("refs/pull/%d/head", pr)
	line, err := t.repo.commands().Remote(ctx, "ls-remote", "--refs", remoteName, name)
	if err != nil {
		return err
	}
	sha, got, _ := strings.Cut(strings.TrimSpace(line), "\t")
	if got != name || !isID(sha) {
		return fmt.Errorf("cannot resolve %s on origin", name)
	}
	// The sync above fetched the candidate as either a branch or part of trunk.
	p, err := t.repo.preparation("", sha, target, ref)
	if err != nil {
		return fmt.Errorf("cannot verify Stackit PR #%d: %w", pr, err)
	}
	c := stackCandidate{stackRevision: stackRevision{p.branch(), sha}, PR: pr}
	s := localStack{Program: program, Prepared: true, Plan: adapter.StackPlan{Combines: true, Members: p.plan(),
		Combined: &adapter.StackMember{Branch: c.Branch, Commit: sha, Into: target, Number: pr}}}
	fmt.Fprintf(t.out, "Resuming Stackit PR #%d at %s on %s\n", pr, sha, target)
	if landed, err := t.repo.contains(ref, sha); err != nil {
		return err
	} else if landed {
		return t.finishStack(ctx, target, "", s, true)
	}
	markers, err := t.repo.markers(target)
	if err != nil {
		return err
	}
	m, ok := requestFor(markers, c.Branch, sha)
	if !ok {
		return fmt.Errorf("PR #%d is neither queued nor landed on %s", pr, target)
	}
	pinned, err := t.repo.git("show", "-s", "--format=%(trailers:key=Trib-Stackit-PR,valueonly)", m.id)
	if err != nil {
		return err
	}
	if strings.TrimSpace(pinned) != fmt.Sprint(pr) {
		return errors.New("the queue request names a different Stackit PR")
	}
	return t.awaitStack(ctx, target, "", s, limit, every)
}
