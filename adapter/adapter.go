// Package adapter is the contract between trib and the programs that connect it to
// other tools. An adapter gets one JSON request on its standard input and writes one
// JSON answer to its standard output. If it can't answer, it says why on its standard
// error and exits with a status other than 0. Adapters can be in any language: this
// package only saves the ones in Go some work.
//
// ADAPTERS.md has the rest.
package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

// Version changes when an older adapter would misunderstand a request. New fields
// alone don't change it, so ignore those you don't know.
const Version = 1

// PrivatePrefix begins the names of environment variables that trib passes on to
// adapters and hooks, and hides from checks.
const PrivatePrefix = "TRIB_ADAPTER_"

// StacksRequest asks what each branch builds on. The adapter runs in a clone of the
// repository, so it can use git there.
type StacksRequest struct {
	Version int    `json:"version"`
	Ask     string `json:"ask"`    // "stacks"
	Remote  string `json:"remote"` // git's name for where the branches are, such as origin
	Target  string `json:"target"` // the branch that work lands on, such as main
	// Branches are the ones on the remote that haven't landed.
	Branches []string `json:"branches"`
}

// StacksAnswer has the branches that the tool knows about, in any order. trib works
// out the others from the commits.
type StacksAnswer struct {
	Branches []StackedBranch `json:"branches"`
}

// StackedBranch says that a branch builds on another, or directly on the target.
type StackedBranch struct {
	Name string `json:"name"`
	On   string `json:"on"`
}

// PullsRequest asks which pull requests are open, and what people said about them.
type PullsRequest struct {
	Version int    `json:"version"`
	Ask     string `json:"ask"`    // "pulls"
	Remote  string `json:"remote"` // git's name for where the branches are, such as origin
	Target  string `json:"target"` // the branch that work lands on, such as main
	// Branches are the ones on the remote that haven't landed, and now and then those that
	// have and that trib is about to delete.
	Branches []string `json:"branches"`
}

// PullsAnswer has at most one open pull request for each branch. If there are several,
// the one into the target counts, or else the newest.
type PullsAnswer struct {
	Pulls []Pull `json:"pulls"`
	// Closed has the newest pull request of branches without an open one, as far as that is
	// easy to find out. Unless it was merged, trib doesn't land its commits.
	Closed []Pull `json:"closed,omitempty"`
}

// Pull is a pull request, or whatever the forge calls that.
type Pull struct {
	Head   string `json:"head,omitempty"` // exact commit at the forge, required for closed ones and for Stackit consolidations
	Branch string `json:"branch"`
	Into   string `json:"into"` // the branch it asks to be merged into
	Number int    `json:"number"`
	Title  string `json:"title"`
	URL    string `json:"url"`
	Draft  bool   `json:"draft,omitempty"`
	// Stacked says that the forge has it in a stack, and so doesn't let its base change.
	Stacked bool `json:"stacked,omitempty"`
	// Ended is when a closed one was closed, and Merged says that it was merged then.
	Ended  time.Time `json:"ended,omitzero"`
	Merged bool      `json:"merged,omitempty"`
	// Reviews are the last word of each person who may change the repository. Leave out
	// those who only commented, and programs.
	Reviews []Review `json:"reviews,omitempty"`
}

// Review is what someone decided about a pull request. Whether that still counts once
// there are newer commits is up to trib.
type Review struct {
	By     string `json:"by"`
	Says   string `json:"says"`             // Approved or Changes
	Commit string `json:"commit,omitempty"` // what they looked at, in full
	// Time is when they said it, if the forge doesn't know what they looked at. trib then
	// takes what was on the branch, if that hasn't changed since.
	Time time.Time `json:"time,omitzero"`
}

const (
	Approved = "approved"
	Changes  = "changes" // they asked for some
)

// MergeRequest asks for files that git can't merge because both sides changed the same
// lines. The adapter should only settle what is certain, since no person looks at it.
type MergeRequest struct {
	Version int            `json:"version"`
	Ask     string         `json:"ask"` // "merge"
	Files   []ConflictFile `json:"files"`
}

// ConflictFile has all three versions of a file, which are always text.
type ConflictFile struct {
	Path   string `json:"path"`
	Base   string `json:"base"`   // what both sides started from
	Ours   string `json:"ours"`   // on the target
	Theirs string `json:"theirs"` // of the work that is to land
}

// MergeAnswer has the files that could be merged. Leave out the others.
type MergeAnswer struct {
	Files []MergedFile `json:"files"`
}

// MergedFile is the whole file, without any conflict left in it.
type MergedFile struct {
	Path   string  `json:"path"`
	Merged *string `json:"merged"`
}

// Merge is the main function of an adapter that answers MergeRequests.
func Merge(answer func(context.Context, MergeRequest) (MergeAnswer, error)) {
	run(func(ctx context.Context) error { return serve(ctx, os.Stdin, os.Stdout, "merge", answer) })
}

// NewsRequest is what someone sent to the page's /hooks/forge. Anyone can do that, so the
// first thing to find out is whether it does come from the forge.
type NewsRequest struct {
	Version int               `json:"version"`
	Ask     string            `json:"ask"`     // "news"
	Headers map[string]string `json:"headers"` // their names are in lower case
	Body    []byte            `json:"body"`    // in base64, because a signature is about each byte
}

// NewsAnswer says what it is about. trib only takes it as a reason to look, so it does no
// harm if something comes twice or late.
type NewsAnswer struct {
	Refused bool   `json:"refused,omitempty"` // it isn't from the forge
	News    []News `json:"news"`
}

// News is something that changed on the forge.
type News struct {
	Kind   string `json:"kind"`             // Pushed or PullChanged
	Branch string `json:"branch,omitempty"` // if that is known
}

const (
	Pushed      = "pushed"
	PullChanged = "pull-changed" // or what people said about it did
)

// DeployRequest asks for a commit to run in a stage's environment. trib asks the same
// again every few seconds until the answer is Deployed or Failed, maybe from another
// process, since trib can be what is being deployed. So the adapter only starts what isn't
// under way yet, and answers right away.
type DeployRequest struct {
	Version int    `json:"version"`
	Ask     string `json:"ask"`    // "deploy"
	Stage   string `json:"stage"`  // its name in trib.yaml
	Commit  string `json:"commit"` // in full
	// Since is when somebody asked for this. A deployment of the same commit that failed
	// before then doesn't count, because they want another try.
	Since time.Time `json:"since"`
}

// DeployAnswer is how far that has got.
type DeployAnswer struct {
	State string `json:"state"`         // Deploying, Deployed or Failed
	Why   string `json:"why,omitempty"` // what it waits for, or why it failed
	URL   string `json:"url,omitempty"` // where a person can follow it
}

const (
	Deploying = "deploying"
	Deployed  = "deployed" // everything runs that commit
	Failed    = "failed"
)

// WorkersRequest asks for a number of workers, which are machines or processes that run
// `trib work`. trib asks when the number changes, and the same again every minute, so that
// one that died is replaced. The adapter only starts and stops what it has to, and answers
// right away: trib sees a worker once that connects.
type WorkersRequest struct {
	Version int    `json:"version"`
	Ask     string `json:"ask"` // "workers"
	Want    int    `json:"want"`
}

// WorkersAnswer says how many there are now, those that are still starting included.
type WorkersAnswer struct {
	Have int    `json:"have"`
	Why  string `json:"why,omitempty"` // why that isn't what trib wants
	// CanDrain lets trib ask for fewer workers while checks run. Stopping
	// workers must give their checks time to finish, even on a full rollout.
	CanDrain bool `json:"can_drain,omitempty"`
}

// Workers is the main function of an adapter that answers WorkersRequests.
func Workers(answer func(context.Context, WorkersRequest) (WorkersAnswer, error)) {
	run(func(ctx context.Context) error { return serve(ctx, os.Stdin, os.Stdout, "workers", answer) })
}

// RunningRequest asks what each service in a stage's environment runs. trib asks now and
// then, to notice if that isn't what somebody promoted.
type RunningRequest struct {
	Version int    `json:"version"`
	Ask     string `json:"ask"`   // "running"
	Stage   string `json:"stage"` // its name in trib.yaml
}

// RunningAnswer has the services that a deployment goes to, except those that never had one.
type RunningAnswer struct {
	Services []Service `json:"services"`
}

// Service is one of them.
type Service struct {
	Name   string `json:"name"`
	Commit string `json:"commit"` // in full
}

// DeployWithRunning is Deploy for an adapter that can also answer RunningRequests.
func DeployWithRunning(deploy func(context.Context, DeployRequest) (DeployAnswer, error), running func(context.Context, RunningRequest) (RunningAnswer, error)) {
	run(func(ctx context.Context) error { return oneOf(ctx, on("deploy", deploy), on("running", running)) })
}

// Deploy is the main function of an adapter that answers DeployRequests.
func Deploy(answer func(context.Context, DeployRequest) (DeployAnswer, error)) {
	run(func(ctx context.Context) error { return serve(ctx, os.Stdin, os.Stdout, "deploy", answer) })
}

// Stacks is the main function of an adapter that answers StacksRequests.
func Stacks(answer func(context.Context, StacksRequest) (StacksAnswer, error)) {
	run(func(ctx context.Context) error { return serve(ctx, os.Stdin, os.Stdout, "stacks", answer) })
}

// Forge is the main function of an adapter that answers PullsRequests.
func Forge(answer func(context.Context, PullsRequest) (PullsAnswer, error)) {
	run(func(ctx context.Context) error { return serve(ctx, os.Stdin, os.Stdout, "pulls", answer) })
}

// ForgeWithNews is Forge for an adapter that can also read what the forge sends.
func ForgeWithNews(pulls func(context.Context, PullsRequest) (PullsAnswer, error), news func(context.Context, NewsRequest) (NewsAnswer, error)) {
	run(func(ctx context.Context) error { return oneOf(ctx, on("pulls", pulls), on("news", news)) })
}

// handler answers one kind of request.
type handler struct {
	ask   string
	serve func(context.Context, io.Reader) error
}

func on[Q, A any](ask string, answer func(context.Context, Q) (A, error)) handler {
	return handler{ask, func(ctx context.Context, in io.Reader) error { return serve(ctx, in, os.Stdout, ask, answer) }}
}

// oneOf has the right one of several handlers answer.
func oneOf(ctx context.Context, handlers ...handler) error {
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		return fmt.Errorf("reading the request: %w", err)
	}
	var what struct{ Ask string }
	json.Unmarshal(data, &what) // serve says it if that doesn't work
	for _, h := range handlers {
		if h.ask == what.Ask {
			return h.serve(ctx, bytes.NewReader(data))
		}
	}
	return handlers[0].serve(ctx, bytes.NewReader(data))
}

func run(serve func(context.Context) error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serve(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", filepath.Base(os.Args[0]), err)
		os.Exit(1)
	}
}

func serve[Q, A any](ctx context.Context, in io.Reader, out io.Writer, ask string, answer func(context.Context, Q) (A, error)) error {
	data, err := io.ReadAll(in)
	if err != nil {
		return fmt.Errorf("reading the request: %w", err)
	}
	var what struct {
		Version int
		Ask     string
	}
	if err := json.Unmarshal(data, &what); err != nil {
		return fmt.Errorf("reading the request: %w", err)
	}
	if what.Version != Version || what.Ask != ask {
		return fmt.Errorf("can't answer %q, version %d", what.Ask, what.Version)
	}
	var q Q
	if err := json.Unmarshal(data, &q); err != nil {
		return fmt.Errorf("reading the request: %w", err)
	}
	a, err := answer(ctx, q)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(a)
}

// RiskRequest is what the hook for risk gets. It runs in a clone that has the commits.
type RiskRequest struct {
	Version int        `json:"version"`
	Event   string     `json:"event"` // risk
	Repo    string     `json:"repo"`
	Branch  string     `json:"branch"` // where the work is to land
	Head    string     `json:"head"`   // its newest commit
	Work    []RiskWork `json:"work"`
}

// RiskWork is something that waits to land.
type RiskWork struct {
	Commit string   `json:"commit"`
	Branch string   `json:"branch"`
	Title  string   `json:"title"`
	Author string   `json:"author"`
	Files  []string `json:"files"` // what it changes
}

// RiskAnswer says how risky each piece of work is, by a team's own measure. Work that
// isn't in it is treated as if nobody had asked.
type RiskAnswer struct {
	Work []Risk `json:"work"`
}

// Risk is what a team makes of a piece of work. Level can be any short text: trib only
// shows it. Alone is what makes a difference: the work is then tested by itself.
type Risk struct {
	Commit string `json:"commit"`
	Level  string `json:"level"`
	Reason string `json:"reason,omitempty"`
	Alone  bool   `json:"alone,omitempty"`
}

// PromotionRequest asks a hook about a change to one destination. The same
// request may arrive again, including after the watcher restarts.
type PromotionRequest struct {
	Version int    `json:"version"`
	Event   string `json:"event"` // promotion
	Repo    string `json:"repo"`
	Branch  string `json:"branch"`
	Stage   string `json:"stage"`
	From    string `json:"from"` // empty if unknown
	Commit  string `json:"commit"`
	Config  string `json:"config"` // Git blob ID of the policy in force
}

// PromotionAnswer has exactly one decision. No valid response is distinct
// from both an explicit refusal and an answer that asks for more time.
type PromotionAnswer struct {
	Passed  *bool  `json:"passed,omitempty"`
	Pending bool   `json:"pending,omitempty"`
	Reason  string `json:"reason,omitempty"`
}
