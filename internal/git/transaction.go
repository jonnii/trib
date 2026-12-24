package git

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

type PushMode int

const (
	// WithLease requires the ref to hold Old, or to be absent if Old is empty.
	WithLease PushMode = iota
	FastForward
	Force
)

// RefUpdate describes one remote ref change. Empty New deletes the ref.
type RefUpdate struct {
	Mode PushMode
	Ref  Ref
	Old  string
	New  string
}

// Transaction applies all updates together. Build both the remote push and
// the local update from the same expected and replacement object IDs.
type Transaction []RefUpdate

// Push publishes a transaction atomically. Never invoke Git without a
// refspec: that would let push.default choose what to publish.
func (r Repository) Push(ctx context.Context, remote string, tx Transaction) error {
	if len(tx) == 0 {
		return errors.New("cannot push an empty ref transaction")
	}
	_, err := r.Remote(ctx, tx.pushArgs(remote)...)
	return err
}

func (tx Transaction) pushArgs(remote string) []string {
	args := []string{"push", "--quiet", "--no-verify"}
	if len(tx) > 1 {
		args = append(args, "--atomic")
	}
	for _, u := range tx {
		if u.Mode == WithLease {
			args = append(args, "--force-with-lease="+u.Ref.String()+":"+u.Old)
		}
	}
	args = append(args, remote)
	for _, u := range tx {
		spec := u.New + ":" + u.Ref.String()
		if u.Mode == Force {
			spec = "+" + spec
		}
		args = append(args, spec)
	}
	return args
}

// UpdateRefInput applies lease checks locally. Git only checks fast-forwards
// on push, so callers must mirror the accepted value after a successful push.
func (tx Transaction) UpdateRefInput() string {
	var input strings.Builder
	for _, u := range tx {
		switch {
		case u.New == "" && u.Old != "":
			fmt.Fprintf(&input, "delete %s %s\n", u.Ref, u.Old)
		case u.New == "":
			fmt.Fprintf(&input, "delete %s\n", u.Ref)
		case u.Mode != WithLease:
			fmt.Fprintf(&input, "update %s %s\n", u.Ref, u.New)
		case u.Old == "":
			fmt.Fprintf(&input, "create %s %s\n", u.Ref, u.New)
		default:
			fmt.Fprintf(&input, "update %s %s %s\n", u.Ref, u.New, u.Old)
		}
	}
	return input.String()
}
