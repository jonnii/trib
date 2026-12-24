package adapter

import (
	"context"
	"errors"
	"fmt"
)

// A stacking tool can also help to land a whole stack at once. trib land --stack asks it on the
// machine of whoever hands the stack over, with their access: first what the stack is, then to
// get it ready, and at the end to tidy up. trib checks that the commits are what they should
// be, decides whether they may land, and is the only one that pushes to the target.

// PrepareRequest asks for a stack to be made ready to land.
type PrepareRequest struct {
	Version int    `json:"version"`
	Ask     string `json:"ask"`    // "prepare"
	Remote  string `json:"remote"` // git's name for where the branches are, such as origin
	Target  string `json:"target"` // the branch that it lands on, such as main
	Branch  string `json:"branch"` // the top of the stack
	// Plan is the answer to the same question without one. There, the adapter only says what
	// the stack is and changes nothing. With it, it gets exactly that ready. It can be asked
	// again if that was interrupted, and then goes on from there.
	Plan *StackPlan `json:"plan,omitempty"`
	// Number is set in place of Branch and Plan to ask about a combined pull request that was
	// made earlier, perhaps on another machine. The answer is the plan that it was made with,
	// Combined included, and nothing changes. It can be closed already.
	Number int `json:"number,omitempty"`
}

// StackPlan is a stack that can land.
type StackPlan struct {
	// Members are the pull requests of the stack, from the bottom to the top. They can't
	// leave out one that has the work of another.
	Members []StackMember `json:"members"`
	// Combines says that the tool makes one more pull request with all of them, and that this
	// is what lands. Otherwise the top of the stack does.
	Combines bool `json:"combines,omitempty"`
	// Combined is that pull request, once it is there.
	Combined *StackMember `json:"combined,omitempty"`
	// Keep is anything that the adapter needs to know later. trib only gives it back.
	Keep string `json:"keep,omitempty"`
	// Notes are for whoever runs trib land.
	Notes []string `json:"notes,omitempty"`
}

// StackMember is a pull request in a stack.
type StackMember struct {
	Branch string `json:"branch"`
	Commit string `json:"commit"` // in full
	Into   string `json:"into"`   // the branch below it, or what the stack is built on
	Number int    `json:"number"`
	URL    string `json:"url"`
}

// FinishRequest says what became of a stack that was made ready.
type FinishRequest struct {
	Version int    `json:"version"`
	Ask     string `json:"ask"` // "finish"
	Remote  string `json:"remote"`
	Target  string `json:"target"`
	// Landed says that it is on the target. Otherwise it won't land as it is, and the adapter
	// puts everything back as it was. It can be asked again if that was interrupted.
	Landed bool      `json:"landed"`
	Plan   StackPlan `json:"plan"`
}

// FinishAnswer says that this is done. If it isn't, the adapter fails.
type FinishAnswer struct {
	Done bool   `json:"done"`
	Why  string `json:"why,omitempty"` // what a person should know about it
}

func (StackPlan) needs() string    { return "members" }
func (FinishAnswer) needs() string { return "done" }

func (a FinishAnswer) check() error {
	if !a.Done {
		return errors.New("it says that it isn't done")
	}
	return nil
}

func (a StackPlan) check() error {
	if len(a.Members) == 0 {
		return errors.New("the stack has no members")
	}
	seen := map[string]bool{}
	for i, m := range a.Members {
		if err := m.check(); err != nil {
			return err
		}
		if seen[m.Branch] {
			return fmt.Errorf("the stack has %s twice", m.Branch)
		}
		if i > 0 && m.Into != a.Members[i-1].Branch {
			return fmt.Errorf("%s goes into %s, and not into %s below it", m.Branch, m.Into, a.Members[i-1].Branch)
		}
		seen[m.Branch] = true
	}
	if a.Combined == nil {
		return nil
	}
	if !a.Combines {
		return errors.New("it has a combined pull request, and doesn't say that it combines them")
	}
	return a.Combined.check()
}

func (m StackMember) check() error {
	switch {
	case m.Branch == "" || m.Into == "":
		return errors.New("a member of the stack doesn't say its branch or what it goes into")
	case m.Number <= 0:
		return fmt.Errorf("the pull request for %s has no number", m.Branch)
	case !fullHash.MatchString(m.Commit):
		return fmt.Errorf("%s isn't at a full commit hash: %q", m.Branch, m.Commit)
	}
	return nil
}

// StacksThatLand is Stacks for an adapter that can also get a whole stack ready to land.
func StacksThatLand(stacks func(context.Context, StacksRequest) (StacksAnswer, error),
	prepare func(context.Context, PrepareRequest) (StackPlan, error),
	finish func(context.Context, FinishRequest) (FinishAnswer, error)) {
	run(func(ctx context.Context) error {
		return oneOf(ctx, on("stacks", stacks), on("prepare", prepare), on("finish", finish))
	})
}
