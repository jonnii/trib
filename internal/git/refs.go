package git

import (
	"context"
	"slices"
	"strings"
)

// CommitID identifies a resolved commit, distinct from a revision expression.
type CommitID string

// BranchName is an unqualified name, such as main or fix/queue.
type BranchName string

func (b BranchName) Ref() Ref { return Branch(string(b)) }

// Ref names a fully qualified ref, suitable as an update destination.
// Constructors qualify names. Git validates them when applying the update.
type Ref string

func Branch(name string) Ref               { return Ref("refs/heads/" + name) }
func Tag(name string) Ref                  { return Ref("refs/tags/" + name) }
func RemoteBranch(remote, name string) Ref { return Ref("refs/remotes/" + remote + "/" + name) }

func (r Ref) String() string { return string(r) }

func (r Ref) BranchName() (string, bool) {
	return strings.CutPrefix(string(r), "refs/heads/")
}

// Revision is a read-only expression such as HEAD~1 or an annotated tag.
// Return arguments so callers can use the same resolver with a read cache.
type Revision string

func (r Revision) VerifyCommit() []string { return r.verify("commit") }
func (r Revision) VerifyTree() []string   { return r.verify("tree") }
func (r Revision) verify(kind string) []string {
	return []string{"rev-parse", "--verify", "--end-of-options", string(r) + "^{" + kind + "}"}
}

// RemoteRefs returns the commits that some refs of a remote point to, without those it
// doesn't have. This is a snapshot. A later push still needs its own leases.
func (r Repository) RemoteRefs(ctx context.Context, remote string, refs ...Ref) (map[Ref]CommitID, error) {
	found := map[Ref]CommitID{}
	if len(refs) == 0 {
		return found, nil
	}
	args := []string{"ls-remote", "--refs", remote}
	for _, ref := range refs {
		args = append(args, ref.String())
	}
	out, err := r.Remote(ctx, args...)
	if err != nil {
		return nil, err
	}
	// ls-remote accepts patterns. Only exact ref names count.
	for line := range strings.Lines(out) {
		id, name, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
		if ok && slices.Contains(refs, Ref(name)) {
			found[Ref(name)] = CommitID(id)
		}
	}
	return found, nil
}
