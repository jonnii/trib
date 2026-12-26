package engine

import (
	"fmt"
	"slices"
	"strings"

	cfg "github.com/jonnii/trib/internal/config"
)

// hotfixRules is what a hotfix for a stage needs, and what of that can wait until it has
// landed. They are those of the commit of the main branch that the hotfixes are on top of.
// That went through all checks and a person put it there, so no hotfix can loosen them.
type hotfixRules struct {
	stage string
	asks  []string // what whoever hands one over has to answer
	uses  []cfg.Use
	// limited says that a hotfix needs only uses. Otherwise it needs all checks, and says
	// itself which of them it skips.
	limited bool
}

func (r Repo) hotfixRules(ref, stage, commit string) (hotfixRules, error) {
	h := hotfixRules{stage: stage}
	base, _, err := r.offLine(commit, ref)
	if err != nil || base == "" {
		return h, err
	}
	config, err := r.config(base)
	if err != nil {
		return h, nil // it ran with that, so this isn't the time to argue: all checks count
	}
	of, err := config.Stage(stage)
	if err != nil {
		return h, nil // the stage is new
	}
	if of.Hotfix != nil {
		h.asks = of.Hotfix.Attest
	}
	h.uses, h.limited = config.HotfixUses(of)
	return h, nil
}

// hotfixRejection holds a policy decision so each caller can report it in context.
type hotfixRejection struct {
	why               string
	missingSkipReason bool
}

// checkHotfix applies the shared policy before handover and again when landing.
func (r Repo) checkHotfix(ref, stage, base string, q *Request) (hotfixRules, hotfixRejection, error) {
	why, err := r.stray(q.SHA, base, ref)
	if err != nil || why != "" {
		return hotfixRules{}, hotfixRejection{why: why}, err
	}
	q.skipped, q.why, err = r.skips(base + ".." + q.SHA)
	if err != nil {
		return hotfixRules{}, hotfixRejection{}, err
	}
	if len(q.skipped) > 0 && q.why == "" {
		return hotfixRules{}, hotfixRejection{missingSkipReason: true}, nil
	}
	rules, err := r.hotfixRules(ref, stage, base)
	if err != nil {
		return hotfixRules{}, hotfixRejection{}, err
	}
	return rules, hotfixRejection{why: rules.refuses(q.skipped)}, nil
}

// refuses says why a hotfix can't skip some checks, if so.
func (h hotfixRules) refuses(skipped []string) string {
	var needed []string
	for _, use := range h.uses {
		if h.limited && slices.Contains(skipped, use.Name) {
			needed = append(needed, use.Name)
		}
	}
	if len(needed) == 0 {
		return ""
	}
	return fmt.Sprintf("it skips %s, which every hotfix for %s needs. The other checks wait until it has landed anyway", strings.Join(needed, ", "), h.stage)
}

// before has the checks that a hotfix needs before it lands. Without rules, those are all
// of the stages before its own that aren't about an environment, except those it skips. What a
// check does comes from the hotfix, like for any other work.
func (h hotfixRules) before(config *Config, skipped []string) (Stage, error) {
	if _, err := config.Stage(h.stage); err != nil {
		return Stage{}, err
	}
	// It takes the place of the first stage, so these checks go before all others.
	s := Stage{Name: config.Stages[0].Name}
	if h.limited {
		for _, use := range h.uses {
			if err := config.Has(use); err != nil {
				return Stage{}, fmt.Errorf("a hotfix for %s needs %s, but this one %w", h.stage, use, err)
			}
			s.Uses, s.Checks = append(s.Uses, use), append(s.Checks, use.Name)
		}
		return s, nil
	}
	for _, stage := range h.full(config) {
		for _, name := range stage.Checks {
			if slices.Contains(s.Checks, name) || slices.Contains(skipped, name) {
				continue
			}
			s.Checks = append(s.Checks, name)
			if i := slices.IndexFunc(stage.Uses, func(u cfg.Use) bool { return u.Name == name }); i >= 0 {
				s.Uses = append(s.Uses, stage.Uses[i])
			}
		}
	}
	return s, nil
}

// after has the checks that run once a hotfix has landed, by the stage that they belong to. They
// are the ones that it skips, and all that its rules don't ask for in the same way.
func (h hotfixRules) after(config *Config, skipped []string) (stages []Stage, err error) {
	first, err := h.before(config, skipped)
	if err != nil {
		return nil, err
	}
	var seen []string
	for _, stage := range h.full(config) {
		stage.Checks = slices.DeleteFunc(slices.Clone(stage.Checks), func(name string) bool {
			check := config.Used(stage, name)
			done := slices.Contains(first.Checks, name) && config.Used(first, name).Equal(check)
			id := name + "\x00" + check.Asks()
			again := slices.Contains(seen, id)
			seen = append(seen, id)
			return done || again
		})
		if len(stage.Checks) > 0 {
			stages = append(stages, stage)
		}
	}
	return stages, nil
}

// full lists the stages before a hotfix's that can check it. What needs an environment is
// left out, since hotfixes only go to one, and what needs a package, since that is made once a
// hotfix goes there.
func (h hotfixRules) full(config *Config) (stages []Stage) {
	for _, stage := range config.Stages {
		if stage.Name == h.stage {
			break
		}
		if stage.Environment == "" {
			stage.Checks = slices.DeleteFunc(slices.Clone(stage.Checks), func(name string) bool { return len(config.Checks[name].Needs) > 0 })
			stages = append(stages, stage)
		}
	}
	return stages
}

// later names the checks that a hotfix landed without because its rules let them wait, and
// not because it skips them.
func (h hotfixRules) later(config *Config, skipped []string) (checks []string, err error) {
	stages, err := h.after(config, skipped)
	for _, stage := range stages {
		for _, name := range stage.Checks {
			if !slices.Contains(skipped, name) && !slices.Contains(checks, name) {
				checks = append(checks, name)
			}
		}
	}
	return checks, err
}

// unproven says why a hotfix can't go to a stage, if it can't. It has to have passed all checks
// that it doesn't go without, and somebody has to have answered for it.
func (t *Trib) unproven(ref, stage, commit string) (string, error) {
	config, err := t.repo.config(commit)
	if err != nil {
		return err.Error(), nil
	}
	skipped, _, err := t.repo.skips(commit)
	if err != nil {
		return "", err
	}
	rules, err := t.repo.hotfixRules(ref, stage, commit)
	if err != nil {
		return "", err
	}
	message, err := t.repo.git("log", "-1", "--format=%B", commit)
	if err != nil {
		return "", err
	}
	if open := readAttestation(message).unanswered(rules.asks); len(open) > 0 {
		return fmt.Sprintf("nobody answered for %s: %s", short(commit), strings.Join(open, " ")), nil
	}
	s, err := rules.before(config, skipped)
	if err != nil {
		return err.Error(), nil
	}
	found, _, err := t.evidence(commit)
	if err != nil {
		return "", err
	}
	checks, err := t.planChecks(config, s, commit, found)
	if err != nil {
		return "", err
	}
	checks = slices.DeleteFunc(checks, func(c plannedCheck) bool { return c.evidence != "" })
	if len(checks) > 0 {
		return fmt.Sprintf("nothing says that %s passed %s", short(commit), strings.Join(names(checks), ", ")), nil
	}
	return "", nil
}

// refuseHotfixes says why a commit can't go to a stage because of hotfixes, if so: it is one
// that can't go there, or it lacks one that is there. It returns fix if the commit is a hotfix.
func (t *Trib) refuseHotfixes(line []string, ref, stage, from, to string) (fix bool, why string, err error) {
	branch := t.repo.at(hotfixBranch(stage))
	tip, err := t.repo.ref(branch)
	if err != nil {
		return false, "", err
	}
	at := slices.Index(line, to)
	if at < 0 {
		if tip == "" {
			return false, "", nil
		}
		if _, own, err := t.repo.offMainline(tip, line); err != nil || !slices.Contains(own, to) {
			return false, "", err
		}
		// Going back to an earlier one is fine too.
		if related, err := t.related(from, to); err != nil {
			return true, "", err
		} else if !related {
			return true, fmt.Sprintf("%s runs %s now, which %s isn't on top of", stage, short(from), short(to)), nil
		}
		why, err = t.unproven(ref, stage, to)
		return true, why, err
	}
	seen := map[string]bool{}
	for _, tip := range []string{tip, from} {
		if tip == "" {
			continue
		}
		base, own, err := t.repo.offMainline(tip, line)
		if err != nil {
			return false, "", err
		}
		if len(own) == 0 || slices.Index(line, base) <= at {
			continue // going back takes them away on purpose
		}
		for _, fix := range own {
			if seen[fix] {
				continue
			}
			seen[fix] = true
			if in, _, err := t.repo.mended(fix, base, to); err != nil {
				return false, "", err
			} else if in == "" {
				about, err := t.repo.history(fix, 0, 1)
				if err != nil {
					return false, "", err
				}
				return false, fmt.Sprintf("it lacks the hotfix %s (%s). Promote a newer commit that has it, or land something with the trailer %s: %s that takes its place",
					short(fix), about[0].Title, hotfixTrailer, short(fix)), nil
			}
		}
	}
	return false, "", nil
}

// related says whether one of two commits leads to the other.
func (t *Trib) related(a, b string) (bool, error) {
	if a == "" || b == "" {
		return true, nil
	}
	if on, err := t.repo.contains(a, b); err != nil || on {
		return on, err
	}
	return t.repo.contains(b, a)
}

// runsHotfix says whether an environment runs a hotfix that may be checked there, though
// the stage before has never seen it.
func (t *Trib) runsHotfix(ref, stage, running string) (bool, error) {
	base, own, err := t.repo.offLine(running, ref)
	if err != nil || base == "" || len(own) == 0 {
		return false, err
	}
	why, err := t.unproven(ref, stage, running)
	return why == "", err
}

// stray says what a branch has that doesn't belong in a hotfix: commits that the main
// branch got after what the environment runs.
func (r Repo) stray(work, head, ref string) (string, error) {
	base, err := r.git("merge-base", work, ref)
	if exitCode(err) == 1 {
		return "", nil // merging it says so
	} else if err != nil {
		return "", err
	}
	on, err := r.contains(head, base)
	if err != nil || on {
		return "", err
	}
	n, err := r.count(head, base)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("it also has %s that landed since, up to %s. Move only the fix: git rebase --onto %s %s", commits(n), short(base), short(head), short(base)), nil
}
