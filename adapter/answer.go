package adapter

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
)

// Answer is what an adapter can say. Each kind has a field that has to be there, because
// "there is nothing" and "I didn't find out" would otherwise look the same.
type Answer interface {
	// needs is the name of that field, if there has to be one.
	needs() string
	// check says what is wrong with the rest.
	check() error
}

// Read reads an adapter's answer, which has to be a pointer to one of the kinds here. It
// fails if anything that trib relies on is missing or unknown. Fields that trib doesn't
// know are fine.
func Read(data []byte, answer Answer) error {
	// A promotion hook with nothing to explain can return just its verdict.
	if a, ok := answer.(*PromotionAnswer); ok {
		switch v := string(bytes.TrimSpace(data)); v {
		case "true", "false":
			passed := v == "true"
			*a = PromotionAnswer{Passed: &passed}
			return nil
		}
	}
	if err := json.Unmarshal(data, answer); err != nil {
		return err
	}
	var has map[string]json.RawMessage
	if err := json.Unmarshal(data, &has); err != nil {
		return err
	}
	if name := answer.needs(); name != "" && (has[name] == nil || string(has[name]) == "null") {
		return fmt.Errorf("it has no %q", name)
	}
	return answer.check()
}

func (StacksAnswer) needs() string    { return "branches" }
func (PullsAnswer) needs() string     { return "pulls" }
func (DeployAnswer) needs() string    { return "state" }
func (RunningAnswer) needs() string   { return "services" }
func (WorkersAnswer) needs() string   { return "have" }
func (MergeAnswer) needs() string     { return "files" }
func (PromotionAnswer) needs() string { return "" }
func (RiskAnswer) needs() string      { return "work" }
func (a NewsAnswer) needs() string {
	if a.Refused {
		return ""
	}
	return "news"
}

func (a PromotionAnswer) check() error {
	if (a.Passed != nil) == a.Pending {
		return errors.New("expected passed (true or false) or pending (true)")
	}
	return nil
}

func (a RiskAnswer) check() error {
	for i, w := range a.Work {
		switch {
		case w.Commit == "":
			return fmt.Errorf("it doesn't say which commit answer %d is about", i+1)
		case w.Level == "":
			return fmt.Errorf("it has no level for %s", w.Commit)
		}
	}
	return nil
}

func (a StacksAnswer) check() error {
	seen := map[string]bool{}
	for i, b := range a.Branches {
		switch {
		case b.Name == "":
			return fmt.Errorf("branch %d has no name", i+1)
		case b.On == "":
			return fmt.Errorf("it doesn't say what %s is on", b.Name)
		case seen[b.Name]:
			return fmt.Errorf("it has %s twice", b.Name)
		}
		seen[b.Name] = true
	}
	return nil
}

func (a PullsAnswer) check() error {
	if err := checkPulls(a.Pulls, false); err != nil {
		return err
	}
	return checkPulls(a.Closed, true)
}

var fullHash = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

func checkPulls(pulls []Pull, closed bool) error {
	seen := map[string]bool{}
	for i, p := range pulls {
		switch {
		case p.Branch == "":
			return fmt.Errorf("pull request %d of the list has no branch", i+1)
		case seen[p.Branch]:
			return fmt.Errorf("it has two pull requests for %s, and it isn't clear which one counts", p.Branch)
		case p.Number <= 0:
			return fmt.Errorf("the pull request for %s has no number", p.Branch)
		case !closed && p.Into == "":
			return fmt.Errorf("it doesn't say what #%d goes into", p.Number)
		case p.Head != "" && !fullHash.MatchString(p.Head):
			return fmt.Errorf("the head of #%d isn't a full commit hash: %q", p.Number, p.Head)
		case closed && p.Head == "":
			return fmt.Errorf("it doesn't say what the head of #%d was", p.Number)
		case closed && p.Ended.IsZero():
			return fmt.Errorf("it doesn't say when #%d was closed", p.Number)
		}
		seen[p.Branch] = true
		for _, r := range p.Reviews {
			switch {
			case r.By == "":
				return fmt.Errorf("a review of #%d doesn't say who it is by", p.Number)
			case r.Says != Approved && r.Says != Changes:
				return fmt.Errorf("the review of #%d by %s says %q, which isn't %s or %s", p.Number, r.By, r.Says, Approved, Changes)
			case r.Commit == "" && r.Time.IsZero():
				return fmt.Errorf("the review of #%d by %s has no commit and no time", p.Number, r.By)
			case r.Commit != "" && !fullHash.MatchString(r.Commit):
				return fmt.Errorf("the review of #%d by %s isn't about a full commit hash: %q", p.Number, r.By, r.Commit)
			}
		}
	}
	return nil
}

func (a NewsAnswer) check() error {
	if a.Refused && len(a.News) > 0 {
		return errors.New("it refused this, and has news from it")
	}
	for _, n := range a.News {
		if n.Kind != Pushed && n.Kind != PullChanged {
			return fmt.Errorf("it has news of the kind %q, which isn't %s or %s", n.Kind, Pushed, PullChanged)
		}
	}
	return nil
}

func (a DeployAnswer) check() error {
	if !slices.Contains([]string{Deploying, Deployed, Failed}, a.State) {
		return fmt.Errorf("state %q isn't %s, %s or %s", a.State, Deploying, Deployed, Failed)
	}
	return nil
}

func (a RunningAnswer) check() error {
	for i, s := range a.Services {
		if s.Name == "" || s.Commit == "" {
			return fmt.Errorf("service %d has no name or no commit", i+1)
		}
	}
	return nil
}

func (a WorkersAnswer) check() error {
	if a.Have < 0 {
		return fmt.Errorf("there can't be %d workers", a.Have)
	}
	return nil
}

func (a MergeAnswer) check() error {
	seen := map[string]bool{}
	for i, f := range a.Files {
		switch {
		case f.Path == "":
			return fmt.Errorf("file %d has no path", i+1)
		case f.Merged == nil:
			return fmt.Errorf("it doesn't say what %s is once merged", f.Path)
		case seen[f.Path]:
			return fmt.Errorf("it has %s twice", f.Path)
		}
		seen[f.Path] = true
	}
	return nil
}

// An adapter in Go that finds nothing has a nil list, and that is written as an empty one.

func (a StacksAnswer) MarshalJSON() ([]byte, error) {
	type plain StacksAnswer
	a.Branches = list(a.Branches)
	return json.Marshal(plain(a))
}

func (a PullsAnswer) MarshalJSON() ([]byte, error) {
	type plain PullsAnswer
	a.Pulls = list(a.Pulls)
	return json.Marshal(plain(a))
}

func (a NewsAnswer) MarshalJSON() ([]byte, error) {
	type plain NewsAnswer
	a.News = list(a.News)
	return json.Marshal(plain(a))
}

func (a RunningAnswer) MarshalJSON() ([]byte, error) {
	type plain RunningAnswer
	a.Services = list(a.Services)
	return json.Marshal(plain(a))
}

func (a MergeAnswer) MarshalJSON() ([]byte, error) {
	type plain MergeAnswer
	a.Files = list(a.Files)
	return json.Marshal(plain(a))
}

func list[T any](l []T) []T {
	if l == nil {
		return []T{}
	}
	return l
}
