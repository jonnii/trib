package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"time"
)

type stackCandidate struct {
	stackRevision
	PR  int    `json:"pr"`
	URL string `json:"url"`
}
type stackResult struct {
	preparation
	State         string         `json:"state"`
	Consolidation stackCandidate `json:"consolidation"`
	Message       string         `json:"message"`
	Warnings      []string       `json:"warnings"`
}

type stackClient struct {
	*Trib
	executable string
}

// Stackit and its write credentials stay on the submitting machine.
func (t stackClient) stackit(ctx context.Context, want string, args ...string) (stackResult, error) {
	var out stackResult
	cmd := exec.CommandContext(ctx, t.executable, append(append([]string{"merge"}, args...), "--no-interactive", "--json")...)
	cmd.Dir = t.repo.Dir
	var diag bytes.Buffer
	cmd.Stderr = &diag
	data, err := cmd.Output()
	parse := json.Unmarshal(data, &out)
	if err != nil {
		if out.Message != "" {
			return out, fmt.Errorf("stackit: %s", out.Message)
		}
		return out, fmt.Errorf("stackit merge %s (requires Stackit 0.32 or newer): %w %s", args[0], err, strings.TrimSpace(diag.String()))
	}
	if parse != nil || out.Version != 1 || out.State != want {
		return out, fmt.Errorf("expected a version 1 %s response from Stackit", want)
	}
	for _, warning := range out.Warnings {
		fmt.Fprintln(t.out, "stackit:", warning)
	}
	return out, nil
}

// LandStack remembers the exact preparation locally before requesting a
// landing. A later invocation can finish cleanup even after the PR merged.
func (t *Trib) LandStack(ctx context.Context, target, title string, wait, preview, abort bool, limit, every time.Duration) error {
	return (stackClient{t, "stackit"}).landStack(ctx, target, title, wait, preview, abort, limit, every)
}

func (t stackClient) landStack(ctx context.Context, target, title string, wait, preview, abort bool, limit, every time.Duration) error {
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
	local := fmt.Sprintf("refs/trib/local-stacks/%x", sha256.Sum256([]byte(target+"\x00"+branch)))
	var result stackResult
	if err := t.repo.readReport(local, &result); err != nil {
		return err
	}
	if abort {
		if result.State != "prepared" {
			return errors.New("no locally prepared stack to withdraw on " + branch)
		}
		if landed, err := t.repo.contains(ref, result.Consolidation.SHA); err != nil {
			return err
		} else if landed {
			return errors.New("stack already landed, run trib land --stack to finish cleanup")
		}
		return t.finishStack(ctx, target, local, result.Consolidation, true)
	}
	if result.State == "prepared" && !preview {
		if landed, err := t.repo.contains(ref, result.Consolidation.SHA); err != nil {
			return err
		} else if landed {
			return t.finishStack(ctx, target, local, result.Consolidation, false)
		}
	}
	worker := t.repo.workerStatus(target, nil)
	ready := worker != nil && worker.State != "quiet" && slices.Contains(worker.Capabilities, stackCapability)
	if !preview && !ready {
		return fmt.Errorf("update trib watch -land and its forge adapter first: no active worker advertises %s", stackCapability)
	}
	config, err := t.repo.config(ref)
	if err != nil {
		return err
	}
	if config.Adapters.Forge == "" {
		return errors.New("stack landing needs a forge adapter on " + target)
	}
	if preview || result.State == "" {
		args := []string{"ship", "--prepare-only", "--branch", branch}
		plan, err := t.stackit(ctx, "planned", append(args, "--dry-run")...)
		if err != nil {
			return err
		}
		if plan.Base.Branch != target || len(plan.Members) == 0 || plan.Members[len(plan.Members)-1].stackRevision != (stackRevision{branch, tip}) {
			return errors.New("Stackit selected a different target or tip")
		}
		for _, m := range plan.Members {
			fmt.Fprintf(t.out, "  #%d %s at %s into %s\n", m.PR, m.Branch, short(m.SHA), m.Base)
		}
		if preview {
			if !ready {
				fmt.Fprintf(t.out, "worker needs %s before submitting\n", stackCapability)
			}
			return nil
		}
		if err := t.checkLanding(tip, ref, target); err != nil {
			return err
		}
		result, err = t.stackit(ctx, "prepared", append(args, "--yes")...)
		if err != nil {
			return err
		}
		c := result.Consolidation
		if c.PR <= 0 || !isID(c.SHA) || c.Branch != result.branch() || result.Repository != plan.Repository || result.Base.Branch != target || !slices.Equal(result.Members, plan.Members) {
			return fmt.Errorf("Stackit preparation differs from preview, nothing queued. Inspect PR #%d at %s", c.PR, c.SHA)
		}
		data, _ := json.Marshal(result)
		if err := t.repo.publish(ctx, local, string(data), false); err != nil {
			return err
		}
		if err := t.repo.fetch(ctx, target); err != nil {
			return err
		}
	}
	c := result.Consolidation
	fmt.Fprintf(t.out, "Stackit PR #%d at %s: %s\n", c.PR, short(c.SHA), c.URL)
	if len(result.Members) == 0 || result.Members[len(result.Members)-1].SHA != tip {
		return errors.New("the stack tip changed; withdraw the old preparation with trib land --stack --abort")
	}
	p, err := t.repo.preparation(c.Branch, c.SHA, target, ref)
	if err != nil {
		return err
	}
	if p.Base != result.Base || p.Repository != result.Repository || !slices.Equal(p.Members, result.Members) {
		return errors.New("prepared commit differs from Stackit response")
	}
	for _, m := range p.Members {
		if sha, err := t.repo.ref(branchRefs + m.Branch); err != nil || sha != m.SHA {
			return fmt.Errorf("%s changed; withdraw the stale preparation with trib land --stack --abort", m.Branch)
		}
	}
	if err := t.checkLanding(c.SHA, ref, target); err != nil {
		return err
	}
	if title == "" {
		title = fmt.Sprintf("Land Stackit PR #%d (%d pull requests)", c.PR, len(p.Members))
	}
	if err := t.submitStack(ctx, target, title, c); err != nil {
		return err
	}
	if !wait {
		fmt.Fprintf(t.out, "resume from any clone with trib land --stack --resume %d -ref %s\n", c.PR, target)
		return nil
	}
	return t.awaitStack(ctx, target, local, c, limit, every)
}

func (t stackClient) awaitStack(ctx context.Context, target, local string, c stackCandidate, limit, every time.Duration) error {
	waiting := ctx
	if limit > 0 {
		var cancel context.CancelFunc
		waiting, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	if err := t.await(waiting, target, c.Branch, c.SHA, every); err != nil {
		if errors.Is(err, ErrWaiting) {
			fmt.Fprintf(t.out, "resume from any clone with trib land --stack --resume %d -ref %s\n", c.PR, target)
		}
		return err
	}
	return t.finishStack(ctx, target, local, c, false)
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

func (t stackClient) finishStack(ctx context.Context, target, local string, c stackCandidate, abort bool) error {
	action, state := "finalize", "finalized"
	if abort {
		action, state = "abort", "aborted"
		markers, err := t.repo.markers(target)
		if err != nil {
			return err
		}
		for _, m := range markers {
			if m.branch != c.Branch {
				continue
			}
			if m.head != c.SHA {
				return errors.New("the stack request has been replaced")
			}
			if _, err := t.repo.commands().Remote(ctx, "push", "--quiet", "--no-verify", "--force-with-lease="+m.ref+":"+m.id, remoteName, ":"+m.ref); err != nil {
				return err
			}
		}
	}
	if result, err := t.stackit(ctx, state, action, "--pr", fmt.Sprint(c.PR), "--head", c.SHA, "--yes"); err != nil {
		return fmt.Errorf("Stackit %s for #%d at %s incomplete, repeat the command: %w", action, c.PR, c.SHA, err)
	} else if result.Consolidation.PR != c.PR || result.Consolidation.stackRevision != c.stackRevision {
		return errors.New("Stackit reported cleanup of a different preparation")
	}
	fmt.Fprintf(t.out, "Stackit PR #%d %s\n", c.PR, state)
	if local == "" {
		return nil
	}
	_, err := t.repo.git("update-ref", "-d", local)
	return err
}

// ResumeStack follows an existing request or finalizes a landing. It never
// prepares, submits or withdraws work. GitHub retains refs/pull after closure.
func (t *Trib) ResumeStack(ctx context.Context, target string, pr int, limit, every time.Duration) error {
	return (stackClient{t, "stackit"}).resume(ctx, target, pr, limit, every)
}

func (t stackClient) resume(ctx context.Context, target string, pr int, limit, every time.Duration) error {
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
	fmt.Fprintf(t.out, "Resuming Stackit PR #%d at %s on %s\n", pr, sha, target)
	if landed, err := t.repo.contains(ref, sha); err != nil {
		return err
	} else if landed {
		return t.finishStack(ctx, target, "", c, false)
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
	return t.awaitStack(ctx, target, "", c, limit, every)
}
