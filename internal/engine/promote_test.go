package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/internal/protocol"
)

// withDeploys is withEnvironments, where trib can deploy to production. Its first commit
// runs everywhere.
func withDeploys(t *testing.T) (a, b *fixture, staging, production *host, first string) {
	a, b, staging, production = withEnvironments(t)
	a.write("trib.yaml", strings.TrimSpace(a.git("show", "HEAD:trib.yaml"))+"\n    deploy: test\n    notice: [deploy]\n")
	a.git("commit", "-q", "-m", "deploy it")
	a.git("push", "-q", "origin", "main")
	first = a.git("rev-parse", "main")
	staging.running.Store(first)
	production.running.Store(first)
	b.deploying("")
	return a, b, staging, production, first
}

// deploying sets what the adapter answers.
func (f *fixture) deploying(state string) {
	f.t.Helper()
	data, err := json.Marshal(adapter.DeployAnswer{State: state, URL: "https://host.example"})
	if err != nil {
		f.t.Fatal(err)
	}
	f.answers("deploy", string(data))
}

func (f *fixture) preview(commit string) *PromotionPreview {
	f.t.Helper()
	p, err := f.PreviewPromotion(f.t.Context(), PromoteOptions{Branch: "main", Stage: "production", Commit: commit})
	if err != nil {
		f.t.Fatal(err)
	}
	return p
}

func (f *fixture) promote(from, commit string) error {
	f.out.Reset()
	return f.Promote(context.Background(), PromoteOptions{
		Branch: "main", Stage: "production", Commit: commit, From: from,
		Wait: WaitOptions{Interval: 20 * time.Millisecond},
	})
}

func (f *fixture) promoted() Promotion {
	f.t.Helper()
	if past := f.stage("production").Environment.Promotions; len(past) > 0 {
		return past[0]
	}
	return Promotion{}
}

func TestPromotionPollFetchesStageInputs(t *testing.T) {
	a, b := twoMachines(t)
	a.work("topic", "file", "")
	head := a.git("rev-parse", "HEAD")
	hotfix := hotfixBranch("production")
	shared := []string{protocol.Done + "production", protocol.Live + "production", protocol.Passes + "staging",
		"refs/tags/env/production", "refs/tags/confidence/staging", protocol.Hotfixes + "production"}
	push := []string{"push", "-q", "origin", "HEAD:main", "HEAD:refs/heads/" + hotfix, "topic",
		"HEAD:" + protocol.Events + "main", "HEAD:" + protocol.Queue + "main"}
	for _, ref := range shared {
		push = append(push, "HEAD:"+ref)
	}
	a.git(push...)
	if err := b.repo.fetchPromotion(t.Context(), "main"); err != nil {
		t.Fatal(err)
	}
	for _, ref := range append(shared, b.repo.at(hotfix), b.repo.at("main")) {
		if id, err := b.repo.ref(ref); err != nil || id != head {
			t.Errorf("got %s at %s, want %s: %v", ref, id, head, err)
		}
	}
	for _, ref := range []string{protocol.Branches + "topic", protocol.Events + "main", protocol.Queue + "main"} {
		if id, err := b.repo.ref(ref); err != nil || id != "" {
			t.Errorf("unexpected %s at %s: %v", ref, id, err)
		}
	}
	if b.repo.fetchedWithin(time.Minute) {
		t.Fatal("promotion poll recorded a full fetch")
	}
}

func TestPromoteFromTrib(t *testing.T) {
	a, b, staging, production, first := withDeploys(t)
	stop := b.watch()
	eventually(t, "production passes", func() bool { return a.shared("confidence/production") == first })
	a.write("deploy/start", "x")
	a.git("commit", "-q", "-m", "start it otherwise\n\nCo-Authored-By: Robot <r@localhost>")
	a.git("push", "-q", "origin", "main")
	second := a.git("rev-parse", "main")
	staging.running.Store(second)
	eventually(t, "staging passes", func() bool { return a.shared("confidence/staging") == second })

	// Without saying what it replaces, it only shows.
	preview := a.preview("")
	if !preview.Shared || preview.DeployError != nil || preview.From != first || preview.To.SHA != second || preview.To.Title != "start it otherwise" || len(preview.Changes) != 1 || preview.Files != 1 || preview.Added != 1 || preview.Cut != 0 {
		t.Fatalf("preview: %+v", preview.Manifest)
	}
	if len(preview.Proof) != 2 || preview.Proof[0].Name != "good" || preview.Proof[0].By != ProofRun || preview.Proof[1].Name != "staging" || preview.Proof[1].By != ProofRun {
		t.Errorf("proofs: %+v", preview.Proof)
	}
	change := preview.Changes[0]
	if !slices.Contains(preview.Look, "It changes deploy/start.") || !slices.Contains(change.Made, "Robot") ||
		len(change.Proof) != 1 || change.Proof[0].By != ProofRun {
		t.Errorf("changes: %+v, look: %q", preview.Changes, preview.Look)
	}
	if err := a.promote("", second); err == nil {
		t.Fatal("accepted a request without -from")
	}
	if a.promoted().ID != "" {
		t.Fatal("showing it asked for it")
	}

	b.deploying("deploying")
	done := make(chan error, 1)
	c := &fixture{newTrib(a.repo, a.backend, new(bytes.Buffer)), t, new(bytes.Buffer), a.log}
	go func() {
		done <- c.Promote(context.Background(), PromoteOptions{
			Branch: "main", Stage: "production", Commit: second, From: first,
			Wait: WaitOptions{Interval: 20 * time.Millisecond},
		})
	}()
	eventually(t, "it is under way", func() bool { p := a.promoted(); return p.State == "deploying" && p.Started })
	asked, _ := os.ReadFile(filepath.Join(b.repo.Dir, ".git", "asked-deploy"))
	if !strings.HasPrefix(string(asked), `{"version":1,"ask":"deploy","stage":"production","commit":"`+second+`","since":"`) {
		t.Errorf("asked %s", asked)
	}
	// trib can be what is being deployed, so another one has to go on from there.
	stop()
	production.running.Store(second)
	b.deploying("deployed")
	stop = b.watch()
	defer stop()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if p := a.promoted(); p.State != "done" || p.Commit != second || p.From != first || p.By == "" || len(a.stage("production").Environment.Promotions) != 1 {
		t.Errorf("promotion = %+v", p)
	}

	// Going back works the same way.
	back := a.preview(first)
	if !back.Back || back.From != second || back.To.SHA != first || len(back.Changes) != 1 || back.Changes[0].SHA != second {
		t.Errorf("rollback preview: %+v", back.Manifest)
	}
	last, err := a.LastPromotion("production")
	if err != nil || last == nil || last.Commit != second || last.State != PromotionStateDone {
		t.Errorf("last promotion = %+v, %v", last, err)
	}
	production.running.Store(first)
	eventually(t, "the tag goes back", func() bool { return a.shared("env/production") == first })
	if err := a.promote(second, first); err == nil || !strings.Contains(err.Error(), "production runs "+short(first)+" now") {
		t.Errorf("err = %v", err)
	}
}

func TestPromotionOfTagOutsideMainline(t *testing.T) {
	a, _, _, _, first := withDeploys(t)
	a.work("topic", "file", "side branch")
	tip := a.git("rev-parse", "topic")
	a.git("push", "-q", "origin", "topic:refs/tags/confidence/staging", first+":refs/tags/env/production")

	// A confidence tag can outlive a rewrite of the target branch.
	e := a.stage("production").Environment
	if e.Ready != tip || !strings.Contains(e.Refused, "was never the newest commit") {
		t.Fatalf("status = %+v", e)
	}
	if _, err := a.PreviewPromotion(t.Context(), PromoteOptions{Branch: "main", Stage: "production"}); err == nil || !strings.Contains(err.Error(), "was never the newest commit") {
		t.Fatalf("preview: %v", err)
	}
	config, err := a.repo.config(first)
	if err != nil {
		t.Fatal(err)
	}
	stage, err := config.Stage("production")
	if err != nil {
		t.Fatal(err)
	}
	p := promoter{Trib: a.Trib}
	why, err := p.refuse(config, first, stage, Ask{From: first, Commit: tip, Time: time.Now()})
	if err != nil || why != e.Refused {
		t.Fatalf("watcher refused with %q, %v, want %q", why, err, e.Refused)
	}
}

func TestWhatCannotBePromoted(t *testing.T) {
	a, b, _, _, first := withDeploys(t)
	stop := b.watch()
	defer stop()
	eventually(t, "production passes", func() bool { return a.shared("confidence/production") == first })
	a.push("x")
	second := a.git("rev-parse", "main")
	eventually(t, "fast passes", func() bool { return a.shared("confidence/fast") == second })
	if m := a.preview(second); m.After != "staging" || m.Verification != VerificationUnverified {
		t.Fatalf("preview: %+v", m.Manifest)
	}
	if err := a.promote(first, second); err == nil || !strings.Contains(err.Error(), "hasn't passed staging") {
		t.Errorf("err = %v", err)
	}
	if err := a.promote(second, first); err == nil || !strings.Contains(err.Error(), "production runs "+short(first)+" now") {
		t.Errorf("err = %v", err)
	}
	// Anyone who can push can ask without that command.
	now := time.Now()
	for _, c := range []struct {
		ask  Ask
		want string
	}{
		{Ask{Commit: second, From: first, Time: now}, "hasn't passed staging"},
		{Ask{Commit: first, From: second, Time: now}, "isn't what it ran"},
		{Ask{Commit: first, From: first, Time: now.Add(-time.Hour)}, "ask again"},
		{Ask{Commit: "main", From: first, Time: now}, "in full"},
		{Ask{Commit: strings.Repeat("a", 40), From: first, Time: now}, "was never the newest commit"},
	} {
		id, err := a.ask(context.Background(), "production", c.ask)
		if err != nil {
			t.Fatal(err)
		}
		eventually(t, "it is refused because "+c.want, func() bool {
			p := a.promoted()
			return p.ID == id && p.State == "refused" && strings.Contains(p.Why, c.want)
		})
	}
	if _, err := os.Stat(filepath.Join(b.repo.Dir, ".git", "asked-deploy")); err == nil {
		t.Error("something was deployed")
	}
}

func TestAFailedDeployment(t *testing.T) {
	a, b, _, _, first := withDeploys(t)
	stop := b.watch()
	defer stop()
	eventually(t, "production passes", func() bool { return a.shared("confidence/production") == first })
	b.answers("deploy", `{"state": "failed", "why": "page is crashed"}`)
	if err := a.promote(first, first); !errors.Is(err, ErrRefused) || !strings.Contains(a.out.String(), "failed") || !strings.Contains(a.out.String(), "page is crashed") {
		t.Errorf("%v\n%s", err, a.out)
	}
	// It can be tried again, and an adapter that doesn't answer gets some time.
	b.answers("deploy", "gibberish")
	if _, err := a.ask(context.Background(), "production", Ask{Commit: first, From: first, Time: time.Now()}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the problem shows", func() bool {
		p := a.promoted()
		return p.State == "deploying" && strings.Contains(p.Why, "isn't right")
	})
	b.answers("deploy", `{"state": "deployed", "why": "but look at this"}`)
	eventually(t, "it is there", func() bool { p := a.promoted(); return p.State == "done" && p.Why == "but look at this" })
}

func CheckPromoteOnThePage(t *testing.T, handler func(context.Context, *Trib, string, string) http.Handler) {
	a, b, _, production, first := withDeploys(t)
	const password = "a long enough password"
	page := httptest.NewServer(handler(context.Background(), a.Trib, "main", password))
	defer page.Close()
	ask := func(method, path, body string, header ...string) (int, string) {
		t.Helper()
		req, err := http.NewRequest(method, page.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth("ann", password)
		for i := 0; i < len(header); i += 2 {
			req.Header.Set(header[i], header[i+1])
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out bytes.Buffer
		out.ReadFrom(res.Body)
		return res.StatusCode, strings.TrimSpace(out.String())
	}
	a.git("tag", "confidence/staging", first)
	a.git("tag", "env/production", first)
	a.git("push", "-q", "origin", "confidence/staging", "env/production")
	order := `{"stage": "production", "commit": "` + first + `", "from": "` + first + `"}`
	if code, _ := ask("POST", "/promote", order); code != 409 {
		t.Errorf("took a promotion that nobody would hear of: %d", code)
	}

	var err error
	if _, err = newPageAsks("http://page.example", password); err == nil {
		t.Error("would send the password in the clear")
	}
	if err = b.WatchPage(page.URL, password); err != nil {
		t.Fatal(err)
	}
	b.deploying("deployed")
	production.running.Store(first)
	stop := b.watch()
	defer stop()
	eventually(t, "the page can promote", func() bool {
		_, status := ask("GET", "/status.json", "")
		return strings.Contains(status, `"promotes":true`)
	})
	if code, _ := ask("POST", "/promote", order, "Sec-Fetch-Site", "cross-site"); code != 403 {
		t.Errorf("another site could promote: %d", code)
	}
	if code, why := ask("POST", "/promote", strings.Replace(order, `"from": "`, `"from": "0`, 1)); code != 409 || !strings.Contains(why, "look again") {
		t.Errorf("%d %s", code, why)
	}
	if code, why := ask("POST", "/promote", order); code != 202 {
		t.Fatalf("%d %s", code, why)
	}
	eventually(t, "it is done", func() bool { p := a.promoted(); return p.State == "done" && p.By == "ann on the page" })
	time.Sleep(100 * time.Millisecond)
	if n := len(a.stage("production").Environment.Promotions); n != 1 {
		t.Errorf("one press made %d promotions", n)
	}

	if code, m := ask("GET", "/releases.json?stage=production&most=5", ""); code != 200 || !strings.Contains(m, `"stage":"production"`) {
		t.Errorf("releases: %d %s", code, m)
	}
	if code, m := ask("GET", "/manifest.json?stage=production", ""); code != 200 || !strings.Contains(m, `"to":{"sha":"`+first) {
		t.Errorf("%d %s", code, m)
	}
	if code, _ := ask("GET", "/diff.txt?from=--output=x&to="+first, ""); code != 400 {
		t.Errorf("diff took an option: %d", code)
	}
	res, err := http.Post(page.URL+"/promote", "application/json", strings.NewReader(order))
	if err != nil || res.StatusCode != 401 {
		t.Errorf("promoted without the password: %v %v", res, err)
	}
}

func TestManifestSaysWhatWasTakenOut(t *testing.T) {
	f := newFixture(t)
	f.write("trib.yaml", strings.TrimSpace(f.git("show", "HEAD:trib.yaml"))+"\n  - name: live\n    environment: https://live.example\n    checks: [good]\n")
	f.git("commit", "-q", "-m", "go live")
	first := f.git("rev-parse", "main")
	f.git("tag", "env/live", first)
	f.write("bad", "x")
	f.git("commit", "-q", "-m", "bad")
	bad := f.git("rev-parse", "main")
	f.git("rm", "-q", "bad")
	f.git("commit", "-q", "-m", "take it out\n\n"+revertTrailer+": "+bad)
	f.write("proven", "x")
	if err := f.Commit(context.Background(), CommitOptions{}, []string{"-m", "proven"}); err != nil {
		t.Fatal(err)
	}
	f.git("tag", "confidence/fast", "main")
	m, err := f.Manifest("main", "live", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Changes) != 3 || m.Files != 1 || m.Refused != "" || m.Back {
		t.Fatalf("manifest = %+v", m)
	}
	if p := m.Changes[0].Proof; len(p) != 1 || p[0].By != "commit" {
		t.Errorf("proof = %+v", p)
	}
	if c := m.Changes[2]; c.SHA != bad || !strings.HasPrefix(c.Gone, "reverted in ") || c.Proof[0].By != "later" {
		t.Errorf("change = %+v", c)
	}
	if len(m.Look) != 1 || !strings.Contains(m.Look[0], "1 change in this range was taken out again") {
		t.Errorf("look = %q", m.Look)
	}
}

func TestServicesThatRunSomethingElse(t *testing.T) {
	_, b, _, _, first := withDeploys(t)
	stage := Stage{Name: "production", Deploy: "test"}
	p := &promoter{Trib: b.Trib, branch: "main"}
	defer b.startRecording(context.Background(), "main")()
	p.events = b.events
	ended := time.Now().UTC()
	if err := p.report(context.Background(), stage, PromotionReport{Past: []Promotion{
		{Commit: "other", State: "refused", Ended: &ended}, {Commit: first, State: "done", Ended: &ended}}}); err != nil {
		t.Fatal(err)
	}
	look := func(watcher string) []Stray {
		t.Helper()
		b.answers("deploy", `{"services": [{"name": "page", "commit": "`+first+`"}, {"name": "watcher", "commit": "`+watcher+`"}]}`)
		p.strayed = nil
		if err := p.findStrays(context.Background(), stage); err != nil {
			t.Fatal(err)
		}
		rep, err := b.repo.promotions("production")
		if err != nil {
			t.Fatal(err)
		}
		return rep.Strays
	}
	if got := look(first); len(got) > 0 {
		t.Errorf("complains about %v", got)
	}
	got := look("0123456789")
	if len(got) != 1 || got[0].Service != "watcher" || !strings.Contains(got[0].String(), "watcher runs 01234567 there, which nobody promoted") {
		t.Fatalf("got %v", got)
	}
	if again := look("0123456789"); len(again) != 1 || !again[0].Since.Equal(got[0].Since) {
		t.Errorf("forgot since when: %v", again)
	}
	if got := look(first); len(got) > 0 {
		t.Errorf("still complains about %v", got)
	}
}

func TestPromotionStateJSON(t *testing.T) {
	got, err := json.Marshal([]PromotionState{PromotionStateDeploying, PromotionStateDone, PromotionStateFailed, PromotionStateRefused})
	if err != nil || string(got) != "[\"deploying\",\"done\",\"failed\",\"refused\"]" {
		t.Fatalf("promotion states: %s, %v", got, err)
	}
}
