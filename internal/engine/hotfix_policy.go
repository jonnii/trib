package engine

import (
	"fmt"
	"slices"
	"strings"
)

// hotfixStage has the checks that a hotfix for a stage needs before it lands, which are those of
// the stages before it. What needs an environment is left out, since hotfixes only go to one.
func hotfixStage(config *Config, stage string, skipped []string) (Stage, error) {
	if _, err := config.Stage(stage); err != nil {
		return Stage{}, err
	}
	// It takes the place of the first stage, so these checks go before all others.
	s := Stage{Name: config.Stages[0].Name}
	for _, before := range config.Stages {
		if before.Name == stage {
			break
		}
		if before.Environment != "" {
			continue
		}
		for _, c := range before.Checks {
			if !slices.Contains(s.Checks, c) && !slices.Contains(skipped, c) {
				s.Checks = append(s.Checks, c)
			}
		}
	}
	return s, nil
}

// unproven says why a hotfix can't go to a stage, if it can't. It has to have passed all checks
// that it doesn't say it skips.
func (t *Trib) unproven(stage, commit string) (string, error) {
	config, err := t.repo.config(commit)
	if err != nil {
		return err.Error(), nil
	}
	skipped, _, err := t.repo.skips(commit)
	if err != nil {
		return "", err
	}
	s, err := hotfixStage(config, stage, skipped)
	if err != nil {
		return err.Error(), nil
	}
	found, _, err := t.repo.evidence(commit)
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
func (t *Trib) refuseHotfixes(ref, stage, from, to string) (fix bool, why string, err error) {
	line, err := t.repo.mainline(ref)
	if err != nil {
		return false, "", err
	}
	branch := t.repo.at(hotfixBranch(stage))
	tip, err := t.repo.ref(branch)
	if err != nil {
		return false, "", err
	}
	if !slices.Contains(line, to) {
		if tip == "" {
			return false, "", nil
		}
		if _, own, err := t.repo.offLine(tip, ref); err != nil || !slices.Contains(own, to) {
			return false, "", err
		}
		// Going back to an earlier one is fine too.
		if related, err := t.related(from, to); err != nil {
			return true, "", err
		} else if !related {
			return true, fmt.Sprintf("%s runs %s now, which %s isn't on top of", stage, short(from), short(to)), nil
		}
		why, err = t.unproven(stage, to)
		return true, why, err
	}
	seen := map[string]bool{}
	for _, tip := range []string{tip, from} {
		if tip == "" {
			continue
		}
		base, own, err := t.repo.offLine(tip, ref)
		if err != nil {
			return false, "", err
		}
		if at := slices.Index(line, base); len(own) == 0 || at < 0 || at <= slices.Index(line, to) {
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
	why, err := t.unproven(stage, running)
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
