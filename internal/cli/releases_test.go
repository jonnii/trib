package cli

import (
	"bytes"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

func TestReleasesText(t *testing.T) {
	at := time.Date(2026, 12, 25, 18, 1, 0, 0, time.Local)
	change := func(sha, title string) engine.Change {
		return engine.Change{SHA: sha, Title: title, Made: []string{"Ada", "Robot"}}
	}
	had, gone := change("cccccccccc", "mend it"), change("dddddddddd", "try it")
	had.Had, gone.Gone = true, "reverted in bbbbbbbb"
	promotion := func(state engine.PromotionState, commit, why string) engine.Promotion {
		return engine.Promotion{Commit: commit, By: "ann", State: state, Why: why, Ended: &at}
	}
	report := &engine.ReleaseReport{Stage: "production", Older: 3, Releases: []engine.Release{
		{Promotion: promotion(engine.PromotionStateDone, "bbbbbbbbbb", ""), Title: "add it", Runs: true, Changes: []engine.Change{change("bbbbbbbbbb", "add it"), had, gone}},
		{Promotion: promotion(engine.PromotionStateFailed, "bbbbbbbbbb", "page is crashed"), Title: "add it", Unknown: "it wasn't known what ran there before"},
		{Promotion: promotion(engine.PromotionStateDone, "aaaaaaaaaa", ""), Title: "start", Hotfix: true, Removed: []engine.Change{change("eeeeeeeeee", "break it")}},
		{Promotion: promotion(engine.PromotionStateDone, "aaaaaaaaaa", ""), Title: "start"},
	}}
	report.Releases[2].Rollout = &engine.Rollout{Given: map[string]string{"package_version": "1.4", "package_digest": "ab12", "release_url": "https://x"}}
	var out bytes.Buffer
	if err := writeReleases(&out, report); err != nil {
		t.Fatal(err)
	}
	const want = `2026-12-25 18:01  bbbbbbbb add it
  runs now, by ann
  brought 3 changes:
    bbbbbbbb add it (Ada with Robot)
    cccccccc mend it (Ada with Robot; ran there already as a hotfix)
    dddddddd try it (Ada with Robot; reverted in bbbbbbbb)

2026-12-25 18:01  bbbbbbbb add it
  by ann, failed: page is crashed
  can't tell what it changed: it wasn't known what ran there before

2026-12-25 18:01  aaaaaaaa start
  a hotfix, by ann
  with package digest ab12, package version 1.4
  took away 1 change:
    eeeeeeee break it (Ada with Robot)

2026-12-25 18:01  aaaaaaaa start
  by ann
  the same as before

3 older, see them with -n 7
`
	if got := out.String(); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
