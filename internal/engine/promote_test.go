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
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/adapter"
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

func (f *fixture) promote(from, commit string) error {
	f.out.Reset()
	return f.Promote(context.Background(), "main", "production", commit, from, false, true, 0, 20*time.Millisecond)
}

func (f *fixture) promoted() Promotion {
	f.t.Helper()
	if past := f.stage("production").Environment.Promotions; len(past) > 0 {
		return past[0]
	}
	return Promotion{}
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
	if err := a.promote("", ""); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"production would go from " + short(first) + " to " + short(second) + " start it otherwise\n  1 change, 1 file, +1 -0\n",
		"good, staging passed\n",
		"worth a look:\n  It changes deploy/start.\n",
		"with Robot, 1 file, +1 -0\n           good passed\n",
		"trib promote -from " + short(first) + " production " + short(second) + "\n",
	} {
		if !strings.Contains(a.out.String(), want) {
			t.Errorf("no %q in:\n%s", want, a.out)
		}
	}
	if a.promoted().ID != "" {
		t.Fatal("showing it asked for it")
	}

	b.deploying("deploying")
	done := make(chan error, 1)
	c := &fixture{newTrib(a.repo, a.backend, new(bytes.Buffer)), t, new(bytes.Buffer), a.log}
	go func() {
		done <- c.Promote(context.Background(), "main", "production", second, first, false, true, 0, 20*time.Millisecond)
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
	if err := a.promote("", first); err != nil || !strings.Contains(a.out.String(), "production would go back from "+short(second)+" to "+short(first)) ||
		!strings.Contains(a.out.String(), "it would take away:\n  "+short(second)) {
		t.Errorf("%v\n%s", err, a.out)
	}
	production.running.Store(first)
	eventually(t, "the tag goes back", func() bool { return a.shared("env/production") == first })
	if err := a.promote(second, first); err == nil || !strings.Contains(err.Error(), "production runs "+short(first)+" now") {
		t.Errorf("err = %v", err)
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
	if err := a.promote("", second); err != nil || !strings.Contains(a.out.String(), "on staging: unverified") {
		t.Fatalf("preview: %v %s", err, a.out)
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
	if err := f.Commit(context.Background(), "", []string{"-m", "proven"}); err != nil {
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

func TestSkippedRelease(t *testing.T) {
	a, b, staging, _, first := withDeploys(t)
	ctx := context.Background()
	for _, stage := range []string{"fast", "staging", "production"} {
		if err := b.Run(ctx, "main", stage); err != nil {
			t.Fatal(err)
		}
	}
	a.push("skipped")
	skipped := a.git("rev-parse", "main")
	a.push("next")
	next := a.git("rev-parse", "main")
	staging.running.Store(next)
	for _, stage := range []string{"fast", "staging"} {
		if err := b.Run(ctx, "main", stage); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Promote(ctx, "main", "production", skipped, first, false, false, 0, 0); err == nil || !strings.Contains(err.Error(), "no recorded pass") {
		t.Fatalf("client: %v", err)
	}
	for _, id := range []string{first, skipped, next} {
		m, err := a.Manifest("origin/main", "production", id)
		if err != nil {
			t.Fatal(err)
		}
		want := "verified"
		if id == skipped {
			want = "superseded"
		}
		if m.Verification != want || m.Choices[1].Verification != "superseded" || m.Choices[2].Verification != "verified" {
			t.Fatalf("verdict %s: %+v", id, m)
		}
		if (m.Refused != "") != (id == skipped) {
			t.Fatalf("preview %s: %s", id, m.Refused)
		}
	}
	// A request can also reach the watcher without going through the CLI.
	id, err := a.ask(ctx, "production", Ask{Commit: skipped, From: first, Time: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	stop := b.watch()
	defer stop()
	eventually(t, "watcher refuses skipped commit", func() bool {
		p := a.promoted()
		return p.ID == id && p.State == "refused" && strings.Contains(p.Why, "no recorded pass")
	})
}

func TestSkippedEnvironmentRollback(t *testing.T) {
	a, b, staging, production := withEnvironments(t)
	ctx := context.Background()
	run := func(stages ...string) {
		t.Helper()
		for _, stage := range stages {
			if err := b.Run(ctx, "main", stage); err != nil {
				t.Fatal(err)
			}
		}
	}
	a.push("skipped")
	skipped := a.git("rev-parse", "main")
	a.push("staged")
	staged := a.git("rev-parse", "main")
	staging.running.Store(staged)
	run("fast", "staging")
	a.push("newest")
	newest := a.git("rev-parse", "main")
	staging.running.Store(newest)
	production.running.Store(newest)
	run("fast", "staging", "production")

	// A manual deployment skipped staging. It cannot inherit the later pass.
	production.running.Store(skipped)
	run("production")
	if s := a.stage("production"); s.State != "waiting" || !strings.Contains(s.Waiting, "no recorded pass") {
		t.Fatalf("skipped: %+v", s)
	}

	// A rollback to a staged commit still needs its own production check.
	production.running.Store(staged)
	production.sick.Store(true)
	if err := b.Run(ctx, "main", "production"); !errors.Is(err, ErrChecksFailed) {
		t.Fatalf("sick rollback: %v", err)
	}
	if s := a.stage("production"); s.State != "failed" {
		t.Fatalf("failed: %+v", s)
	}
	production.sick.Store(false)
	run("production")
	if s := a.stage("production"); s.State != "passed" || s.Tagged != newest || s.Target != staged {
		t.Fatalf("rollback: %+v", s)
	}
}
