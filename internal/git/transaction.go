package git

import (
	"fmt"
	"strings"
)

// RefUpdate replaces a ref only if it still holds Old. An empty Old
// requires the ref to be absent.
type RefUpdate struct {
	Ref string
	Old string
	New string
}

// Transaction applies all updates together. Build both the remote push and
// the local update from the same expected and replacement object IDs.
type Transaction []RefUpdate

func (tx Transaction) PushArgs(remote string) []string {
	args := []string{"push", "--quiet", "--no-verify"}
	if len(tx) > 1 {
		args = append(args, "--atomic")
	}
	for _, u := range tx {
		args = append(args, "--force-with-lease="+u.Ref+":"+u.Old)
	}
	args = append(args, remote)
	for _, u := range tx {
		args = append(args, u.New+":"+u.Ref)
	}
	return args
}

// UpdateRefInput is the input for git update-ref --stdin.
func (tx Transaction) UpdateRefInput() string {
	var input strings.Builder
	for _, u := range tx {
		if u.Old == "" {
			fmt.Fprintf(&input, "create %s %s\n", u.Ref, u.New)
		} else {
			fmt.Fprintf(&input, "update %s %s %s\n", u.Ref, u.New, u.Old)
		}
	}
	return input.String()
}
