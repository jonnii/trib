// Package protocol defines the Git names shared by TRIB clients and watchers.
package protocol

import (
	"net/url"
	"strings"
)

const (
	Root     = "refs/trib/"
	Branches = Root + "branches/" // private local copies of remote branches
	Events   = Root + "events/"   // one log per target branch
	Queue    = Root + "queue/"    // one queue report per target branch
	Live     = Root + "live/"     // current checks per stage
	Workers  = Root + "workers/"  // disposable heartbeats
	Passes   = Root + "passes/"   // history of confidence tags per stage
	Hotfixes = Root + "hotfixes/" // one report per stage
	Tests    = Root + "tests/"    // what is known about single tests, per target branch
	Promote  = Root + "promote/"
	Asked    = Promote + "asked/" // latest promotion request per stage
	Done     = Promote + "done/"  // promotion results per stage
	Given    = Root + "given/"    // what steps that others need answered, per step

	Requests        = Root + "requests/"
	RequestBranches = "trib/requests/" // for clients that can only push branches
	HotfixBranches  = "trib/hotfix/"
	// pauses are among those, which every trib knows not to take for work.
	pauses = RequestBranches + "@pause/"
	mutes  = RequestBranches + "@mute/"

	Announcements        = Root + "announcements/"
	AnnouncementBranches = RequestBranches + "@announce/"
)

// FetchRefspecs mirrors shared refs in place and keeps remote heads separate
// from local work. Fetch only known namespaces so pruning spares local refs.
func FetchRefspecs() []string {
	return mirrors("", "refs/tags/confidence/", "refs/tags/env/", Passes, Live, Workers,
		Requests, Announcements, Queue, Events, Promote, Hotfixes, Tests, Given)
}

// QueueRefspecs includes all branches for ordering, stacks and branch-only requests.
func QueueRefspecs() []string {
	return mirrors("", Workers, Requests, Queue)
}

// AnswerRefspecs refreshes the queue reports and both kinds of request marker.
func AnswerRefspecs() []string {
	return mirrors(RequestBranches, Queue, Requests)
}

// PromotionRefspecs refreshes the deployment answer and the inputs to stage
// verification. Only hotfix branches affect which deployments can pass.
func PromotionRefspecs() []string {
	return mirrors(HotfixBranches, "refs/tags/confidence/", "refs/tags/env/", Passes, Live, Done, Hotfixes)
}

func mirrors(branchPrefix string, prefixes ...string) []string {
	var specs []string
	for _, prefix := range prefixes {
		specs = append(specs, "+"+prefix+"*:"+prefix+"*")
	}
	return append(specs, "+refs/heads/"+branchPrefix+"*:"+Branches+branchPrefix+"*")
}

// RequestPrefix escapes slashes so release and release/next cannot overlap.
func RequestPrefix(target string) string { return Requests + url.PathEscape(target) + "/" }

// RequestBranchPrefix is the branch-only counterpart of RequestPrefix.
func RequestBranchPrefix(target string) string { return RequestBranches + url.PathEscape(target) + "/" }

// TestsOf escapes slashes, like RequestPrefix.
func TestsOf(target string) string { return Tests + url.PathEscape(target) }

// PauseBranch says what is paused for a target. It is a branch, as not everybody can push
// anything else.
func PauseBranch(target string) string { return pauses + url.PathEscape(target) }

// MuteBranch says which tests are muted for a target.
func MuteBranch(target string) string { return mutes + url.PathEscape(target) }

// RequestedBranch maps a push of a request marker back to the work it names.
func RequestedBranch(pushed string) string {
	if rest, ok := strings.CutPrefix(pushed, RequestBranches); ok {
		if _, branch, ok := strings.Cut(rest, "/"); ok {
			return branch
		}
	}
	return pushed
}
