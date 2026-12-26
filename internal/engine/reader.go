package engine

import (
	"context"
	"fmt"
	"sync"
)

// Reader inspects repository history and reports without a check backend.
// Each concurrent task owns its event log. Only the input and timing caches
// can be shared with a private snapshot of the refs.
type Reader struct {
	repo Repo
	// local keeps to this repository. Otherwise, a repository with an origin
	// verifies origin's branch, and its tags are the ones that count.
	local   bool
	inputs  *inputCache
	usual   *usualCache
	mutes   *mutes
	reading struct {
		mu  sync.Mutex
		log *eventLog
	}
}

// OpenReader opens a repository for queries. In local mode it skips fetches.
func OpenReader(dir string, local bool) (*Reader, error) {
	repo, err := openRepo(dir)
	if err != nil {
		return nil, err
	}
	reader := newReader(repo, local)
	return &reader, nil
}

func newReader(repo Repo, local bool) Reader {
	return Reader{repo: repo, local: local, inputs: &inputCache{}, usual: &usualCache{}, mutes: &mutes{}}
}

// sync fetches the branch and tags if they are shared, and returns the ref to
// verify.
func (t *Reader) sync(ctx context.Context, branch string) (ref string, shared bool, err error) {
	t.mutes.of(branch)
	if t.local {
		return t.repo.localRevision(branch), false, nil
	}
	if shared, err = t.repo.hasRemote(); err != nil || !shared {
		return t.repo.localRevision(branch), false, err
	}
	if err := t.repo.fetch(ctx, branch); err != nil {
		return "", false, fmt.Errorf("%w\n(use -local to stay offline)", err)
	}
	return remoteBranchRef(branch), true, nil
}

// Here is the ref that sync returns, without asking the remote for news.
func (t *Reader) Here(branch string) string {
	if shared, err := t.repo.hasRemote(); err == nil && shared && !t.local {
		return remoteBranchRef(branch)
	}
	return t.repo.localRevision(branch)
}
