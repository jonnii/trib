package engine

import (
	"cmp"
	"fmt"
	"strings"
)

func (e Event) workLabel() string {
	work := cmp.Or(e.Title, e.Branch, short(e.Commit))
	if e.Title != "" && e.Branch != "" {
		work += " (" + e.Branch + ")"
	}
	return work
}

// String says what happened, in one line.
func (e Event) String() string {
	work := e.workLabel()
	where := e.Stage
	if e.Branch != "" {
		where = "landing " + work
		if e.Among > 1 {
			where += fmt.Sprintf(" and %d more", e.Among-1)
		}
	}
	said := ""
	switch e.Kind {
	case WorkStarted:
		said = "started: " + work
	case WorkPushed:
		said = "pushed: " + work
	case WorkHandedOver:
		said = "handed over: " + work
	case WorkDropped:
		said = "dropped: " + work
	case WorkGone:
		said = "gone: " + work
	case WorkChecking:
		said = "trying to land: " + work
		if e.Among > 1 {
			said += fmt.Sprintf(", %d together", e.Among)
		}
	case RunEnded:
		if e.Among > 1 {
			work = fmt.Sprintf("%d together", e.Among)
		}
		switch e.State {
		case RunPassed:
			said = "ready to land: " + work
		case RunSplit:
			said = "didn't land: " + work + ", split to find out why"
		default:
			said = "didn't land: " + work
		}
	case WorkHeld:
		said = "held: " + work
	case WorkReleased:
		said = "queued again: " + work
	case WorkPrioritized:
		said = "put first by " + e.By + ": " + work
	case WorkReturned:
		said = "handed back: " + work
	case WorkLanded:
		said = fmt.Sprintf("landed: %s as %s, after %s", work, short(e.Commit), seconds(e.Seconds))
	case PullOpened:
		said = fmt.Sprintf("pull request #%s opened: %s", e.ID, work)
	case PullReviewed:
		said = fmt.Sprintf("pull request #%s %s by %s: %s", e.ID, e.State, e.By, work)
	case PullClosed:
		said = fmt.Sprintf("pull request #%s %s: %s", e.ID, cmp.Or(e.State, "closed or merged"), work)
	case CommitPushed:
		said = fmt.Sprintf("pushed straight to it: %s %s", short(e.Commit), e.Title)
	case CommitReverted:
		said = fmt.Sprintf("reverted %s in %s", shorts(e.Commits), short(e.Commit))
	case CommitsQuarantined:
		said = fmt.Sprintf("quarantined %s in %s", shorts(e.Commits), short(e.Commit))
	case CommitsPutBack:
		said = fmt.Sprintf("put back %s in %s", shorts(e.Commits), short(e.Commit))
	case QuarantineEnded:
		said = "quarantine ended"
		if len(e.Commits) > 0 {
			said += ", kept " + shorts(e.Commits)
		}
	case LineStopped:
		said = "the line stopped"
	case LineStarted:
		said = "the line started again"
	case QueuePaused, QueueResumed:
		what, did := "landing", "paused"
		if e.State == pausedNew {
			what = "handing over work"
		}
		if e.Kind == QueueResumed {
			did = "resumed"
		}
		said = cmp.Or(e.By, "somebody") + " " + did + " " + what
	case LandingStuck:
		said = "can't land anything"
	case LandingUnstuck:
		said = "can land again"
	case BranchesDeleted:
		n, names := len(e.Branches), e.Branches
		more := ""
		if n > 3 {
			names, more = names[:2], fmt.Sprintf(" and %d more", n-2)
		}
		said = "deleted a branch that landed: "
		if n != 1 {
			said = fmt.Sprintf("deleted %d branches that landed: ", n)
		}
		said += strings.Join(names, ", ") + more
	case StageChecking:
		said = fmt.Sprintf("%s: checking %s", e.Stage, short(e.Commit))
	case CheckStarted:
		said = fmt.Sprintf("%s: %s started", where, e.Check)
	case CheckPassed:
		said = fmt.Sprintf("%s: %s passed in %s", where, e.Check, seconds(e.Seconds))
		if n := len(e.Muted); n > 0 {
			said += fmt.Sprintf(", though %s failed, which is muted", listed(e.Muted, n))
		}
	case CheckFailed:
		said = fmt.Sprintf("%s: %s failed in %s", where, withNames(e.Check, e.Tests, len(e.Tests)), seconds(e.Seconds))
	case CheckSkipped:
		said = fmt.Sprintf("%s: %s skipped, evidence in %s", where, e.Check, short(e.Evidence))
		if e.Evidence == "" {
			said = fmt.Sprintf("%s: %s skipped, it passed on the same files before", where, e.Check)
		}
	case StagePassed:
		said = fmt.Sprintf("%s: %s passed", e.Stage, short(e.Commit))
	case StageFailed:
		said = fmt.Sprintf("%s: %s failed %s", e.Stage, short(e.Commit), strings.Join(e.Checks, ", "))
	case StageStuck:
		said = e.Stage + ": can't be checked"
	case StageUnstuck:
		said = e.Stage + ": can be checked again"
	case EvidenceDisproved:
		said = fmt.Sprintf("%s: %s passed on %s, but not from nothing, so that evidence doesn't count any more", e.Stage, e.Check, short(e.Commit))
	case SearchStarted:
		said = fmt.Sprintf("%s: looking for what broke %s among %s", e.Stage, e.Check, commits(e.Among))
	case SearchAnswered:
		said = fmt.Sprintf("%s: search for what broke %s is over", e.Stage, e.Check)
	case EnvironmentChanged:
		said = fmt.Sprintf("%s: runs %s now", e.Stage, short(e.Commit))
	case PromotionChanged:
		said = fmt.Sprintf("%s: promotion to %s by %s: %s", e.Stage, short(e.Commit), e.By, e.State)
	case HotfixLanded:
		said = fmt.Sprintf("%s: hotfix %s can go there: %s", e.Stage, short(e.Commit), e.Title)
		if len(e.Checks) > 0 {
			said += ", without " + strings.Join(e.Checks, ", ")
		}
	case SettingsSkipped:
		said = "settings skipped"
	case SettingsKnown:
		said = "no settings are skipped any more"
	default:
		said = strings.TrimSpace(string(e.Kind) + " " + work)
	}
	if e.Why != "" {
		said += ": " + strings.Join(strings.Fields(e.Why), " ")
	}
	return said
}

func shorts(ids []string) string {
	var all []string
	for _, id := range ids {
		all = append(all, short(id))
	}
	return strings.Join(all, ", ")
}
