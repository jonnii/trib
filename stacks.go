package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/jonnii/trib/adapter"
)

const (
	// adapterTimeout is how long an adapter gets to answer. Landing waits for it.
	adapterTimeout = 30 * time.Second
	// askAgain is how long an answer about stacks lasts if no more work is handed over.
	askAgain = time.Minute
)

// StackSource says where trib learned what builds on what, if a project uses a tool
// for that. Commits alone don't show it once the lower branch has changed.
type StackSource struct {
	From  string `json:"from"`            // the adapter's name in trib.yaml
	Error string `json:"error,omitempty"` // why there is no newer answer from it
}

// Stacks is what the machine landing work last heard from the adapter.
type Stacks struct {
	StackSource
	On map[string]string `json:"on,omitempty"` // for each branch the tool knows, what it builds on
}

// askStacks runs a project's adapter for stacks. trib.yaml only has its name: which
// program that is depends on the machine, because it can hold credentials that
// whoever changes trib.yaml shouldn't get.
func (r Repo) askStacks(ctx context.Context, name, target string, branches []string) (map[string]string, error) {
	program := "trib-stacks-" + name
	question, err := json.Marshal(adapter.StacksRequest{
		Version: adapter.Version, Ask: "stacks", Remote: remoteName, Target: target, Branches: branches})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, adapterTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, program)
	cmd.Dir, cmd.Env = r.Dir, append(cleanEnv(), adapterEnv()...)
	cmd.Stdin = bytes.NewReader(question)
	cmd.WaitDelay = time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, fmt.Errorf("%s isn't installed where trib watch runs", program)
		}
		if ctx.Err() == context.DeadlineExceeded {
			return nil, fmt.Errorf("%s didn't answer within %s", program, adapterTimeout)
		}
		if said := strings.TrimSpace(stderr.String()); said != "" {
			return nil, errors.New(tail(said))
		}
		return nil, fmt.Errorf("%s: %w", program, err)
	}
	var answer adapter.StacksAnswer
	if err := json.Unmarshal(stdout.Bytes(), &answer); err != nil {
		return nil, fmt.Errorf("%s gave an answer that isn't right: %w", program, err)
	}
	on := map[string]string{}
	for _, b := range answer.Branches {
		if slices.Contains(branches, b.Name) {
			on[b.Name] = b.On
		}
	}
	return on, nil
}

// adapterEnv is the part of the environment that only adapters get.
func adapterEnv() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool { return !strings.HasPrefix(kv, adapter.PrivatePrefix) })
}

// learnStacks asks the project's adapter what builds on what, if the last answer is
// old or doesn't cover some of the work. Without an answer, trib goes by the last one,
// and then by the commits, so that trouble with a tool doesn't stop work from landing.
func (l *lander) learnStacks(ctx context.Context, head string, u *unlanded, requests []Request) {
	config, err := l.repo.config(head)
	if err != nil {
		return // whoever needs the rest of it says so
	}
	name := config.Adapters.Stacks
	if name == "" {
		l.report.Stacks = nil
		return
	}
	news := slices.ContainsFunc(requests, func(q Request) bool { return !l.askedAbout[q.SHA] })
	if l.report.Stacks != nil && l.report.Stacks.From == name && !news && time.Since(l.asked) < askAgain {
		return
	}
	s := &Stacks{StackSource: StackSource{From: name}}
	if len(u.tips) > 0 {
		branches := slices.Sorted(maps.Keys(u.tips))
		if s.On, err = l.repo.askStacks(ctx, name, l.branch, branches); err != nil {
			if ctx.Err() != nil {
				return
			}
			s.Error = err.Error()
			was := l.report.Stacks
			if was != nil && was.From == name {
				s.On = was.On
			}
			if was == nil || was.Error != s.Error {
				fmt.Fprintf(l.out, "can't ask %s what builds on what: %v\n", name, err)
			}
		}
	}
	l.report.Stacks, l.asked, l.askedAbout = s, time.Now(), map[string]bool{}
	for _, q := range requests {
		l.askedAbout[q.SHA] = true
	}
}

// unlanded is the work that a branch doesn't have, by name and by commit.
type unlanded struct {
	target  string
	tips    map[string]string          // the newest commit of each branch
	asks    map[string]bool            // the commits that hand work over
	parents map[string][]string        // of each commit
	below   map[string]map[string]bool // every commit that one leads to, itself included
}

func (r Repo) unlanded(target, head string, requests []Request) (*unlanded, error) {
	out, err := r.git("for-each-ref", "--no-merged="+head, "--format=%(objectname) %(refname)", branchRefs)
	if err != nil {
		return nil, err
	}
	u := &unlanded{target: target, tips: map[string]string{}, asks: map[string]bool{}, parents: map[string][]string{}, below: map[string]map[string]bool{}}
	for line := range strings.Lines(out) {
		tip, ref, _ := strings.Cut(strings.TrimSpace(line), " ")
		if name := strings.TrimPrefix(ref, branchRefs); name != target {
			u.tips[name] = tip
		}
	}
	for _, q := range requests {
		u.asks[q.SHA] = true
	}
	if len(u.tips) == 0 {
		return u, nil
	}
	var span strings.Builder
	span.WriteString("^" + head + "\n")
	for _, tip := range u.tips {
		span.WriteString(tip + "\n")
	}
	if out, err = r.gitInput(context.Background(), span.String(), "rev-list", "--parents", "--stdin"); err != nil {
		return nil, err
	}
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		u.parents[f[0]] = f[1:]
	}
	return u, nil
}

// reach returns the commits that one leads to and the target doesn't have.
func (u *unlanded) reach(commit string) map[string]bool {
	if seen, ok := u.below[commit]; ok {
		return seen
	}
	seen, next := map[string]bool{commit: true}, []string{commit}
	for len(next) > 0 {
		for _, p := range u.parents[next[0]] {
			if _, ok := u.parents[p]; ok && !seen[p] {
				seen[p] = true
				next = append(next, p)
			}
		}
		next = next[1:]
	}
	u.below[commit] = seen
	return seen
}

// finished returns the last commit of the work on a branch. That is the newest, except
// that handing the branch over puts an empty one on top.
func (u *unlanded) finished(branch string) string {
	tip := u.tips[branch]
	if parents := u.parents[tip]; u.asks[tip] && len(parents) == 1 {
		return parents[0]
	}
	return tip
}

// has says whether some work includes all that is on a branch.
func (u *unlanded) has(work, branch string) bool {
	below := u.reach(work)
	return below[u.tips[branch]] || below[u.finished(branch)]
}

// inOrder puts work after what it is built on, and otherwise leaves the order alone.
func (u *unlanded) inOrder(requests []Request) []Request {
	var sorted []Request
	seen := map[string]bool{}
	var add func(q Request)
	add = func(q Request) {
		if seen[q.SHA] {
			return
		}
		seen[q.SHA] = true
		for _, below := range requests {
			if _, ok := u.tips[below.Branch]; ok && !seen[below.SHA] && u.has(q.SHA, below.Branch) {
				add(below)
			}
		}
		sorted = append(sorted, q)
	}
	for _, q := range requests {
		add(q)
	}
	return sorted
}

// behind returns the branch that has to land before some work can, according to the
// tool that keeps the stacks. Work that includes the branches below it can go
// ahead: they land with it, as they do in git.
func (u *unlanded) behind(q Request, s *Stacks) string {
	if s == nil {
		return ""
	}
	seen := map[string]bool{q.Branch: true}
	for on := s.On[q.Branch]; on != "" && on != u.target && !seen[on]; on = s.On[on] {
		seen[on] = true
		if _, ok := u.tips[on]; !ok {
			return "" // it landed, or it was deleted
		}
		if !u.has(q.SHA, on) {
			return on
		}
	}
	return ""
}

// holdBack finds the work that has to wait for a branch below it.
func (l *lander) holdBack(u *unlanded, requests []Request) {
	var behind []Verdict
	for _, q := range requests {
		on := u.behind(q, l.report.Stacks)
		if on == "" || verdict(l.report.Returned, q.SHA) != nil {
			continue
		}
		why := "it builds on " + on
		if tip := u.tips[on]; !u.asks[tip] {
			why += ", which has commits that this doesn't and isn't handed over. Hand it over too, or bring this up to date with it"
		} else if verdict(l.report.Returned, tip) != nil {
			why += ", which was handed back"
		} else {
			why += ", which lands first"
		}
		v := Verdict{Request: q.SHA, Time: time.Now(), Why: why}
		if was := verdict(l.report.Behind, q.SHA); was != nil && was.Why == why {
			v.Time = was.Time
		} else {
			fmt.Fprintf(l.out, "%s from %s waits: %s\n", short(q.SHA), q.Branch, why)
		}
		behind = append(behind, v)
	}
	l.report.Behind = behind
}
