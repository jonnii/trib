package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jonnii/trib/internal/git"
	"github.com/jonnii/trib/internal/protocol"
)

// Somebody can mute a test that fails at random. It still runs, but a check doesn't fail
// because of it, for a week. The mutes are on a branch of their own that people push, like a
// pause, so that they count at once and don't have to land behind work that the test fails.
//
// A test can be muted only if trib saw it fail and then pass on the same files. A check that
// failed is let through only if nothing else in its report failed, and the report has all the
// tests that trib knows from before. Without that, a test that takes the whole run down with
// it would hide the ones that never got their turn.

// ErrNotMuted means that a test can't be muted.
const ErrNotMuted RejectionError = "the test wasn't muted"

// muting is what a watcher says that looks for mutes.
const muting = "mutes"

// muteTrailer has the mutes, on the commit that their branch points to.
const muteTrailer = "Trib-Mutes"

// muteTime is how long a mute lasts, and mostMutes how many there can be.
const (
	muteTime  = 7 * 24 * time.Hour
	mostMutes = 50
)

// Mute is a test whose failures don't count.
type Mute struct {
	Check string    `json:"check"`
	Group string    `json:"group,omitempty"`
	Name  string    `json:"name"`
	By    string    `json:"by"`
	Why   string    `json:"why,omitempty"`
	Time  time.Time `json:"time"`
	Until time.Time `json:"until"`
}

// covers says whether a mute is about a test, or about one that it is a part of.
func (m Mute) covers(check, group, name string) bool {
	return m.Check == check && m.Group == group && (m.Name == name || strings.HasPrefix(name, m.Name+"/"))
}

// testID names a test in evidence, without spaces or commas.
func testID(group, name string) string { return url.QueryEscape(group) + ":" + url.QueryEscape(name) }

func fromTestID(id string) (group, name string) {
	g, n, _ := strings.Cut(id, ":")
	group, _ = url.QueryUnescape(g)
	name, _ = url.QueryUnescape(n)
	return group, name
}

// mutes reads the mutes of a branch that count now. Several tasks share one.
type mutes struct {
	mu     sync.Mutex
	branch string
	id     string // of the commit that all is from
	all    []Mute
}

// of says which branch it is about. Hotfixes go by the mutes of the branch that they are off.
func (m *mutes) of(branch string) {
	if isHotfixBranch(branch) {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.branch != branch {
		m.branch, m.id, m.all = branch, "", nil
	}
}

func (m *mutes) target() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.branch
}

// now returns the mutes that count. If they can't be read, none does.
func (m *mutes) now(repo Repo) []Mute {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.branch == "" {
		return nil
	}
	ref := protocol.Branches + protocol.MuteBranch(m.branch)
	id, err := repo.ref(ref)
	if err != nil || id == "" {
		return nil
	}
	if id != m.id {
		all, err := repo.readMutes(id)
		if err != nil {
			return nil
		}
		m.id, m.all = id, all
	}
	return stillMuted(m.all, time.Now())
}

func stillMuted(all []Mute, now time.Time) (left []Mute) {
	for _, m := range all {
		if now.Before(m.Until) && m.Until.Sub(m.Time) <= muteTime {
			left = append(left, m)
		}
	}
	return left
}

func (r Repo) readMutes(commit string) (all []Mute, err error) {
	body, err := r.git("log", "-1", "--format=%b", "--end-of-options", commit, "--")
	if err != nil {
		return nil, err
	}
	if text := said(body, muteTrailer); len(text) > 0 {
		err = json.Unmarshal([]byte(text[0]), &all)
	}
	return all, err
}

// muted says whether all of some tests of a check are muted now, by their IDs.
func (t *Trib) muted(check string, ids []string) bool {
	if len(ids) == 0 {
		return true
	}
	all := t.mutes.now(t.repo)
	return !slices.ContainsFunc(ids, func(id string) bool {
		group, name := fromTestID(id)
		return !slices.ContainsFunc(all, func(m Mute) bool { return m.covers(check, group, name) })
	})
}

// mutedOf returns the IDs of what is muted of a check, for whoever runs it.
func (t *Trib) mutedOf(c plannedCheck) (ids []string) {
	if c.Tests == "" || c.outside {
		return nil
	}
	for _, m := range t.mutes.now(t.repo) {
		if m.Check == c.name {
			ids = append(ids, testID(m.Group, m.Name))
		}
	}
	return ids
}

// onlyMuted returns the IDs of the tests that failed, if those and nothing else are why a
// check did.
func onlyMuted(check string, res Result, ids []string) (failed []string, ok bool) {
	if res.Passed || res.Late > 0 || res.Tests == nil || res.Tests.Trouble != "" || len(ids) == 0 {
		return nil, false
	}
	for _, r := range res.Tests.failed() {
		if !slices.ContainsFunc(ids, func(id string) bool {
			group, name := fromTestID(id)
			return Mute{Check: check, Group: group, Name: name}.covers(check, r.Group, r.Name)
		}) {
			return nil, false
		}
		failed = append(failed, testID(r.Group, r.Name))
	}
	return failed, len(failed) > 0
}

// forgive lets a check pass that failed only because of muted tests. Whoever records that it
// passed has to say that it was so.
func (t *Trib) forgive(c plannedCheck, res *Result) {
	failed, ok := onlyMuted(c.name, *res, t.mutedOf(c))
	if !ok {
		return
	}
	if missing, known := t.missing(c.name, res.Tests); !known || missing > 0 {
		why := fmt.Sprintf("%s of the check didn't run", plural(missing, "other test"))
		if !known {
			why = "trib doesn't know yet which other tests the check has"
		}
		res.Note = strings.TrimPrefix(res.Note+"; "+mutedNames(failed)+" is muted, but this counts, because "+why, "; ")
		return
	}
	res.Passed, res.Twice, res.Muted = true, false, failed
	res.Note = strings.TrimPrefix(res.Note+"; "+mutedNames(failed)+" failed, but is muted", "; ")
}

// mutedNames names the tests of some IDs in a sentence.
func mutedNames(ids []string) string { return listed(mutedList(ids), len(ids)) }

// missing counts the tests that the branch is known to have and a report doesn't.
func (t *Trib) missing(check string, tests *Tests) (n int, known bool) {
	var book TestBook
	if err := t.repo.readReport(protocol.TestsOf(t.mutes.target()), &book); err != nil {
		return 0, false
	}
	there := make(map[[2]string]bool, len(tests.Results))
	for _, r := range tests.Results {
		there[[2]string{r.Group, r.Name}] = true
	}
	for _, c := range book.Checks {
		if c.Name != check {
			continue
		}
		for _, t := range c.Tests {
			if t.Gone != nil {
				continue
			}
			known = true
			if !there[[2]string{t.Group, t.Name}] {
				n++
			}
		}
	}
	return n, known
}

// runForgiving runs a job for a check, and lets it pass if only muted tests failed.
func (t *Trib) runForgiving(ctx context.Context, backend Backend, c plannedCheck, job Job, out io.Writer) (Result, error) {
	res, err := backend.Run(ctx, job, out)
	if err == nil {
		t.forgive(c, &res)
	}
	return res, err
}

// MuteOptions says which test to mute, and why.
type MuteOptions struct {
	Test    string // its name, or that of a test that it is a part of
	Check   string // empty for all that have the test
	Group   string // the same
	By, Why string
	Time    time.Time // when somebody decided it; now if zero
}

// Mute has the failures of a test not count for a week, or for a week from now if it is muted.
func (t *Trib) Mute(ctx context.Context, target string, opts MuteOptions) error {
	if opts.Why = oneLine(opts.Why, longestWhy); opts.Why == "" {
		return errors.New("say why with -why, as others see that")
	}
	return t.changeMutes(ctx, target, func(all []Mute, book TestBook) ([]Mute, string, error) {
		found := mutable(all, book, opts)
		if len(found) == 0 {
			return nil, "", fmt.Errorf("%w: trib watch hasn't seen %s fail and then pass on the same files in the last 14 days; trib tests lists those that did", ErrNotMuted, opts.Test)
		}
		now := cmp.Or(opts.Time, time.Now()).UTC().Truncate(time.Second)
		for _, m := range found {
			m.By, m.Why, m.Time, m.Until = t.asker(opts.By), opts.Why, now, now.Add(muteTime)
			all = append(slices.DeleteFunc(all, func(o Mute) bool { return o.Check == m.Check && o.Group == m.Group && o.Name == m.Name }), m)
			fmt.Fprintf(t.out, "muting %s in %s until %s; it still runs, and trib tests shows how it does\n", m.Name, m.Check, m.Until.Local().Format("Mon 2 Jan 15:04"))
		}
		if len(all) > mostMutes {
			return nil, "", fmt.Errorf("%w: %d tests are muted already, so mend some of them first", ErrNotMuted, mostMutes)
		}
		return all, "Mute " + oneLine(opts.Test, 100), nil
	})
}

// about says whether a test is in the check and the group that somebody named, if they did.
func (o MuteOptions) about(m Mute) bool {
	return (o.Check == "" || o.Check == m.Check) && (o.Group == "" || o.Group == m.Group)
}

// mutable finds what somebody may mute: a test that failed at random or is muted already, or
// one with parts that did.
func mutable(all []Mute, book TestBook, opts MuteOptions) (found []Mute) {
	add := func(m Mute) {
		if opts.about(m) && !slices.Contains(found, m) {
			found = append(found, m)
		}
	}
	for _, m := range all {
		if m.Name == opts.Test {
			add(Mute{Check: m.Check, Group: m.Group, Name: m.Name})
		}
	}
	for _, c := range book.Checks {
		for _, t := range c.Tests {
			m := Mute{Check: c.Name, Group: t.Group, Name: opts.Test}
			if m.covers(c.Name, t.Group, t.Name) && slices.ContainsFunc(t.Failures, func(f TestFailure) bool { return f.Flaky }) {
				add(m)
			}
		}
	}
	return found
}

// Unmute has the failures of a test count again.
func (t *Trib) Unmute(ctx context.Context, target string, opts MuteOptions) error {
	return t.changeMutes(ctx, target, func(all []Mute, _ TestBook) ([]Mute, string, error) {
		left := slices.DeleteFunc(slices.Clone(all), func(m Mute) bool {
			return m.Name == opts.Test && opts.about(m)
		})
		if len(left) == len(all) {
			return nil, "", fmt.Errorf("%s isn't muted", opts.Test)
		}
		fmt.Fprintf(t.out, "%s counts again\n", opts.Test)
		return left, "Unmute " + oneLine(opts.Test, 100), nil
	})
}

// changeMutes pushes what change makes of the mutes. If somebody else was faster, it starts
// over with what they left.
func (t *Trib) changeMutes(ctx context.Context, target string, change func(all []Mute, book TestBook) ([]Mute, string, error)) error {
	if isHotfixBranch(target) {
		return errors.New("hotfixes go by the mutes of the branch that they are off")
	}
	for try := 1; ; try++ {
		ref, shared, err := t.sync(ctx, target)
		if err != nil {
			return err
		}
		if !shared {
			return fmt.Errorf("muting needs a remote named %s", remoteName)
		}
		w, err := t.repo.readWorker(target)
		if err != nil {
			return err
		}
		if !slices.Contains(w.Capabilities, muting) {
			return fmt.Errorf("%w: the trib watch that lands work on %s doesn't know mutes, so failures would still count; it needs a newer version", ErrNotMuted, target)
		}
		name := protocol.MuteBranch(target)
		old, err := t.repo.ref(protocol.Branches + name)
		if err != nil {
			return err
		}
		var all []Mute
		if old != "" {
			if all, err = t.repo.readMutes(old); err != nil {
				return fmt.Errorf("reading %s: %w", name, err)
			}
		}
		var book TestBook
		if err := t.repo.readReport(protocol.TestsOf(target), &book); err != nil {
			return err
		}
		book.forget(time.Now())
		all, title, err := change(stillMuted(all, time.Now()), book)
		if err != nil {
			return err
		}
		slices.SortFunc(all, func(a, b Mute) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Check, b.Check)) })
		data, err := json.Marshal(all)
		if err != nil {
			return err
		}
		head, err := t.repo.commit(ref)
		if err != nil {
			return err
		}
		id, err := t.repo.emptyCommit(ctx, head, t.by.message(title+"\n\n"+muteTrailer+": "+string(data)+"\n"))
		if err != nil {
			return err
		}
		err = t.repo.commands().Push(ctx, remoteName, git.Transaction{{Ref: git.Branch(name), Old: old, New: id}})
		if err == nil {
			return nil
		}
		if try == 3 || !strings.Contains(err.Error(), "stale info") {
			return err
		}
		fmt.Fprintln(t.out, "somebody else changed that in the meantime, trying again")
	}
}

// tidyMutes deletes the branch of the mutes once none is left on it.
func (l *lander) tidyMutes(ctx context.Context) {
	name := protocol.MuteBranch(l.branch)
	id, err := l.repo.ref(protocol.Branches + name)
	if err != nil || id == "" || id == l.unmuted || l.hotfix != "" {
		return
	}
	if all, err := l.repo.readMutes(id); err != nil || len(stillMuted(all, time.Now())) > 0 {
		return
	}
	l.unmuted = id // the remote may not let it do this, so it only tries once
	if err := l.repo.commands().Push(ctx, remoteName, git.Transaction{{Ref: git.Branch(name), Old: id}}); err != nil {
		fmt.Fprintf(l.out, "could not delete %s: %v\n", name, err)
	}
}

// mutedList names all tests of some IDs, but not too many.
func mutedList(ids []string) (names []string) {
	for _, id := range ids[:min(len(ids), mostNamed)] {
		_, name := fromTestID(id)
		names = append(names, oneLine(name, 200))
	}
	return names
}

// didPass says whether a check passed earlier in this process, in a way that still counts.
func (t *Trib) didPass(c plannedCheck) bool {
	p := t.history.passed[c.key]
	return p.took > 0 && t.muted(c.name, p.muted)
}
