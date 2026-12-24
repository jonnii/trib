package git

import "strings"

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
