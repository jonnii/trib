package engine

import (
	"context"
	"slices"
)

// Release is a promotion that reached an environment, or was meant to, and what it changed
// there compared with what ran before.
type Release struct {
	Promotion
	Title  string `json:"title"`            // of its commit
	Runs   bool   `json:"runs,omitempty"`   // whether this is what runs there now
	Hotfix bool   `json:"hotfix,omitempty"` // whether its commit is a hotfix, and not on the branch
	// Changes are what it brought, newest first. Their Proof is empty, because trib doesn't
	// keep all of that for as long as it keeps releases.
	Changes []Change `json:"changes"`
	// Removed are what it took away, newest first, as when somebody goes back.
	Removed []Change `json:"removed"`
	// Unknown says why there is no telling what it changed, if so.
	Unknown string `json:"unknown,omitempty"`
}

// ReleaseReport is what went to a stage's environment, newest first.
type ReleaseReport struct {
	Stage    string    `json:"stage"`
	Releases []Release `json:"releases"`
	Older    int       `json:"older,omitempty"` // how many more trib knows of
}

// SharedReleases is Releases, after hearing what is new from the others.
func (t *Reader) SharedReleases(ctx context.Context, branch, stage string, most int) (*ReleaseReport, error) {
	ref, _, err := t.sync(ctx, branch)
	if err != nil {
		return nil, err
	}
	return t.Releases(ref, stage, most)
}

// Releases lists the newest promotions of a stage that trib began to deploy, with what each
// one changed. It leaves out those that trib refused, since they never got that far.
func (t *Reader) Releases(ref, stageName string, most int) (*ReleaseReport, error) {
	config, err := t.repo.config(ref)
	if err != nil {
		return nil, err
	}
	stage, err := config.Stage(stageName)
	if err != nil {
		return nil, err
	}
	rep, err := t.repo.promotions(stage.Name)
	if err != nil {
		return nil, err
	}
	past := slices.DeleteFunc(rep.Past, func(p Promotion) bool { return p.State == PromotionStateRefused })
	report := &ReleaseReport{Stage: stage.Name, Releases: []Release{}, Older: max(0, len(past)-most)}
	past = past[:len(past)-report.Older]
	if len(past) == 0 {
		return report, nil
	}
	_, running, err := t.repo.tag(stage.EnvironmentTag())
	if err != nil {
		return nil, err
	}
	line, err := t.repo.mainline(ref)
	if err != nil {
		return nil, err
	}
	var steps []step
	for _, p := range past {
		steps = append(steps, t.repo.step(p.From, p.Commit, line))
	}
	on, err := t.repo.stretch(line, steps, len(line))
	if err != nil {
		return nil, err
	}
	for i, p := range past {
		r := Release{Promotion: p, Unknown: steps[i].unknown, Hotfix: len(steps[i].to.own) > 0, Changes: []Change{}, Removed: []Change{}}
		// Going back to a commit and then on to it again are two releases of the same one.
		r.Runs = p.State == PromotionStateDone && p.Commit == running && !slices.ContainsFunc(report.Releases, func(o Release) bool { return o.Runs })
		if r.Unknown == "" {
			if r.Changes, r.Removed, err = t.repo.changed(steps[i], line, on); err != nil {
				return nil, err
			}
		}
		if len(r.Changes) > 0 && r.Changes[0].SHA == p.Commit {
			r.Title = r.Changes[0].Title
		} else if it, err := t.repo.history(p.Commit, 0, 1); err == nil {
			r.Title = it[0].Title
		}
		report.Releases = append(report.Releases, r)
	}
	return report, nil
}

// released says whether trib ever put a commit in an environment.
func (t *Reader) released(ref, commit string) (bool, error) {
	config, err := t.repo.config(ref)
	if err != nil {
		return false, err
	}
	for _, stage := range config.Stages {
		rep, err := t.repo.promotions(stage.Name)
		if err != nil {
			return false, err
		}
		if slices.ContainsFunc(rep.Past, func(p Promotion) bool { return p.State == PromotionStateDone && p.Commit == commit }) {
			return true, nil
		}
	}
	return false, nil
}

// spot is where a commit is: at a place of the branch, or some hotfixes past that.
type spot struct {
	at  int      // place in the line, newest first
	own []string // hotfixes on top of that, newest first
}

// history follows the first parents of a deployment, including its hotfixes.
func (s spot) history(line []string) []string {
	if len(s.own) == 0 {
		return line
	}
	return slices.Concat(s.own, line[s.at:])
}

// step is the way from what an environment ran to what it got.
type step struct {
	from, to spot
	commit   string // what it got
	unknown  string // why this can't be told, if so
}

func (r Repo) step(from, to string, line []string) step {
	s := step{commit: to}
	if from == "" {
		s.unknown = "it wasn't known what ran there before"
	}
	for _, end := range []struct {
		commit string
		spot   *spot
	}{{to, &s.to}, {from, &s.from}} {
		if end.commit == "" {
			continue
		}
		base, own, err := r.offMainline(end.commit, line)
		if err != nil || base == "" {
			s.unknown = short(end.commit) + " isn't in this repository any more"
			continue
		}
		*end.spot = spot{slices.Index(line, base), own}
	}
	return s
}

// stretch is a part of the branch.
type stretch struct {
	first   int      // place of its newest commit in the line
	omitted int      // older changes outside the preview limit
	changes []Change // newest first
}

// between returns what the branch got after one place, up to another. There is none if the
// first one is newer.
func (s stretch) between(after, upTo int) []Change {
	if after <= upTo || upTo-s.first >= len(s.changes) {
		return []Change{}
	}
	end := min(after-s.first, len(s.changes))
	return slices.Clone(s.changes[upTo-s.first : end])
}

// stretch describes the part of the branch that the steps go over. Asking git once for all
// of it is much faster than once for each step. Only previews limit the range.
func (r Repo) stretch(line []string, steps []step, limit int) (stretch, error) {
	oldest, newest := -1, len(line)
	for _, s := range steps {
		if s.unknown == "" && s.from.at != s.to.at {
			oldest, newest = max(oldest, s.from.at, s.to.at), min(newest, s.from.at, s.to.at)
		}
	}
	if oldest < 0 {
		return stretch{}, nil
	}
	n := min(oldest-newest, limit)
	changes, err := r.changesOf(line[newest+n], line[newest], n)
	return stretch{first: newest, changes: changes, omitted: oldest - newest - n}, err
}

// changed says what a step brought to an environment and what it took away, newest first.
func (r Repo) changed(s step, line []string, on stretch) (brought, removed []Change, err error) {
	brought, removed = on.between(s.from.at, s.to.at), on.between(s.to.at, s.from.at)
	hotfixes := func(of, other spot) ([]Change, error) {
		if len(of.own) == 0 {
			return []Change{}, nil
		}
		all, err := r.changesOf(line[of.at], of.own[0], len(of.own))
		return slices.DeleteFunc(all, func(c Change) bool { return slices.Contains(other.own, c.SHA) }), err
	}
	fixes, err := hotfixes(s.to, s.from)
	if err != nil {
		return nil, nil, err
	}
	brought = append(fixes, brought...)
	if fixes, err = hotfixes(s.from, s.to); err != nil {
		return nil, nil, err
	}
	lost := []Change{}
	for _, f := range fixes {
		in, _, err := r.mended(f.SHA, line[s.from.at], s.commit)
		if err != nil {
			return nil, nil, err
		}
		if in == "" {
			lost = append(lost, f)
		} else if i := slices.IndexFunc(brought, func(c Change) bool { return c.SHA == in }); i >= 0 {
			brought[i].Had = true
		}
	}
	removed = append(lost, removed...)
	takenOut(brought)
	takenOut(removed)
	return brought, removed, nil
}
