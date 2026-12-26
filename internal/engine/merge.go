package engine

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// merge returns the files that result from merging work into head, without
// touching any checkout, or why they can't be merged.
func (r Repo) merge(head, work, branch string) (tree, why string, err error) {
	out, err := r.git("merge-tree", "--write-tree", "--name-only", "--no-messages", head, work)
	tree, conflicts, _ := strings.Cut(out, "\n")
	if exitCode(err) == 1 {
		tree, trouble := r.settle(head, work, branch)
		if tree != "" {
			return tree, "", nil
		}
		return "", fmt.Sprintf("conflicts with %s at %s in %s%s", branch, short(head),
			strings.ReplaceAll(conflicts, "\n", ", "), trouble), nil
	}
	if err != nil {
		if _, none := r.git("merge-base", head, work); exitCode(none) == 1 {
			return "", "it shares no history with " + branch, nil
		}
	}
	return tree, "", err
}

func exitCode(err error) int {
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.ExitCode()
	}
	return 0
}

// commitLanding makes the merge that lands some work. It has the work's author.
func (r Repo) commitLanding(tree, head string, q Request, together int, trailers []string) (string, error) {
	return r.makeLanding(tree, head, q, together, trailers, max(0, time.Since(q.Time)).Round(time.Second), "")
}

func (r Repo) makeLanding(tree, head string, q Request, together int, trailers []string, waited time.Duration, more string) (string, error) {
	var message strings.Builder
	// Older clients take a merge's title from the first line of its body.
	title := strings.Join(strings.Fields(q.Title), " ")
	if title == "" {
		title = "Land " + q.Branch
	}
	fmt.Fprintf(&message, "%s\n\n%s\n\n%s: %s request=%s waited=%s together=%d%s\n", title, title,
		landedTrailer, q.Branch, q.SHA, waited, together, more)
	if q.reverts != "" {
		message.WriteString(revertTrailer + ": " + q.reverts + "\n")
	}
	for _, s := range q.restores {
		message.WriteString(backTrailer + ": " + s + "\n")
	}
	for _, s := range q.mends {
		message.WriteString(hotfixTrailer + ": " + s + "\n")
	}
	if len(q.skipped) > 0 {
		message.WriteString(skipTrailer + ": " + strings.Join(q.skipped, ", ") + "\n" + reasonTrailer + ": " + q.why + "\n")
	}
	for _, line := range q.attested.trailers() {
		message.WriteString(line + "\n")
	}
	if settled := r.settler.about(tree, q.SHA); settled != "" {
		message.WriteString(settledTrailer + ": " + settled + "\n")
	}
	for _, tr := range trailers {
		if tr != "" {
			message.WriteString(tr + "\n")
		}
	}
	author, email := q.Author, q.email
	if author == "" || email == "" {
		author, email = "trib", tribAddress
	}
	return r.asTrib(context.Background(), message.String(), "-c", "commit.gpgSign=false",
		"-c", "author.name="+author, "-c", "author.email="+email,
		"commit-tree", tree, "-p", head, "-p", q.SHA)
}

// contains says whether a branch already has a commit.
func (r Repo) contains(ref, commit string) (bool, error) {
	if isID(commit) {
		// This is only worth a look if it was asked for before.
		if out, ok := r.recall(recent(ref)); ok && strings.Contains("\x00\n"+out, "\x00\n"+commit+"\n") {
			return true, nil
		}
	}
	_, err := r.git("merge-base", "--is-ancestor", commit, ref)
	if exitCode(err) == 1 {
		return false, nil
	}
	return err == nil, err
}
