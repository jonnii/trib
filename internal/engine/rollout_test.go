package engine

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/protocol"
)

// testSecrets are what every machine in the tests has for steps.
var testSecrets = map[string]string{"KEY": "key-of-the-deployment", "CDN": "key-of-the-cdn",
	"LINES": "first line\nsecond line\n", "LONGER": "a second line too"}

// rolling is withDeploys, where production takes the given parts, and LOG in the steps stands
// for the fixture's log. It returns the commit that has them, which runs everywhere.
func rolling(t *testing.T, deploy, steps string) (a, b *fixture, production *host, first string) {
	a, b, staging, production, _ := withDeploys(t)
	file := strings.Replace(a.git("show", "HEAD:trib.yaml"), "deploy: test", "deploy: "+deploy, 1)
	a.write("trib.yaml", strings.TrimSpace(file)+"\nsteps:\n"+strings.ReplaceAll(steps, "LOG", a.log+".steps"))
	a.write("src/file", "")
	a.commit("deploy with steps")
	a.git("push", "-q", "origin", "main")
	first = a.git("rev-parse", "main")
	staging.running.Store(first)
	production.running.Store(first)
	return a, b, production, first
}

func (f *fixture) stepped() string {
	data, _ := os.ReadFile(f.log + ".steps")
	return string(data)
}

func (f *fixture) asks(from, commit string) {
	f.t.Helper()
	if _, err := f.ask(f.t.Context(), "production", Ask{Commit: commit, From: from, Time: time.Now()}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) passed(commit string) {
	f.t.Helper()
	eventually(f.t, "production passes", func() bool { return f.shared("confidence/production") == commit })
}

func TestStepsDeployInOrder(t *testing.T) {
	key, cdn := testSecrets["KEY"], testSecrets["CDN"]
	a, b, production, first := rolling(t, "[migrate, test, purge]", `
  migrate:
    run: test -f trib.yaml && echo "migrate $TRIB_COMMIT $TRIB_FROM $TRIB_STAGE $KEY $CDN$TRIB_SECRET_CDN" >>LOG; echo "it says $KEY"; test ! -e bad
    secrets: [KEY]
  purge: {use: test, with: {zone: eu, log: LOG}, secrets: [CDN]}
`)
	_, address := pooled(t, b)
	worker(t, a, address, "other=2", 2)
	b.answers("purge", "1")
	b.watch()
	a.passed(first)
	b.deploying("deploying")
	a.asks(first, first)
	eventually(t, "the adapter has its turn", func() bool { return a.promoted().Why == "test is deploying" })
	if p := a.promoted(); p.Rollout == nil || p.Rollout.Done != 1 || p.URL != "https://host.example" {
		t.Errorf("%+v", p)
	}
	migrated := "migrate " + first + " " + first + " production " + key + " \n"
	if got := a.stepped(); got != migrated {
		t.Fatalf("the steps did:\n%s", got)
	}
	b.deploying("deployed")
	eventually(t, "it failed", func() bool { return a.promoted().Ended != nil })
	if p := a.promoted(); p.State != PromotionStateFailed || p.Why != "purge: it failed: with ***" {
		t.Errorf("%+v", p)
	}
	if got := a.stepped(); got != migrated+"purge production eu "+cdn+" \n" {
		t.Errorf("the steps did:\n%s", got)
	}

	// Once the last part is done, the environment has the last word.
	b.answers("purge", "0")
	production.running.Store("")
	a.asks(first, first)
	eventually(t, "everything ran", func() bool { p := a.promoted(); return p.Rollout != nil && p.Rollout.Done == 3 })
	if p := a.promoted(); p.Ended != nil {
		t.Errorf("done before it runs there: %+v", p)
	}
	production.running.Store(first)
	eventually(t, "it is done", func() bool { return a.promoted().State == PromotionStateDone })

	reports := a.git("--git-dir="+a.git("remote", "get-url", "origin"), "show", protocol.Done+"production:")
	if said := b.said() + reports; strings.Contains(said, key) || strings.Contains(said, cdn) || !strings.Contains(said, "***") {
		t.Errorf("secrets show:\n%s", said)
	}
}

// A check that fails with files kept from before runs again without them. A step must not.
func TestAFailedStepRunsOnce(t *testing.T) {
	a, b, _, first := rolling(t, "release", `
  release: echo ran >>LOG; echo no room; exit 1
`)
	_, address := pooled(t, b)
	worker(t, a, address, "other=2", 2)
	b.watch()
	a.passed(first)
	for tries := range 2 {
		if err := a.promote(first, first); !errors.Is(err, ErrRefused) || !strings.Contains(a.out.String(), "release: it failed: no room") {
			t.Fatalf("%v\n%s", err, a.out)
		}
		if got := strings.Count(a.stepped(), "ran"); got != tries+1 {
			t.Errorf("ran %d times for %d promotions", got, tries+1)
		}
	}
}

func TestAStepThatIsNotDoneYet(t *testing.T) {
	a, b, _, first := rolling(t, "[review, after]", `
  review: echo asked >>LOG; test -e LOG.ok || { echo in review; exit 75; }
  after: echo after >>LOG
`)
	b.watch()
	a.passed(first)
	a.asks(first, first)
	eventually(t, "it is asked again", func() bool {
		p := a.promoted()
		return p.Why == "review isn't done yet: in review" && p.Rollout.Tries > 1
	})
	if err := os.WriteFile(a.log+".steps.ok", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	eventually(t, "it is done", func() bool { return a.promoted().State == PromotionStateDone })
	if got := a.stepped(); !strings.HasSuffix(got, "asked\nafter\n") {
		t.Errorf("the steps did:\n%s", got)
	}
}

// Between two parts, and two tries of one, nothing is under way, so the next trib watch goes on.
func TestTheNextWatchGoesOnWithARollout(t *testing.T) {
	a, b, _, first := rolling(t, "[one, two, three]", `
  one: echo one >>LOG
  two: echo two >>LOG
  three: echo three >>LOG
`)
	asked := Ask{Commit: first, From: first, Time: time.Now()}
	id, err := a.ask(t.Context(), "production", asked)
	if err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	data, err := json.Marshal(PromotionReport{Past: []Promotion{{Ask: asked, ID: id, State: PromotionStateDeploying,
		Rollout: &Rollout{Parts: []string{"one", "two", "three"}, Done: 1, Tries: 3, Began: &began}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.repo.publish(t.Context(), protocol.Done+"production", string(data), true); err != nil {
		t.Fatal(err)
	}
	b.watch()
	eventually(t, "it is done", func() bool { return a.promoted().State == PromotionStateDone })
	if got := a.stepped(); got != "two\nthree\n" {
		t.Errorf("the steps did:\n%s", got)
	}
}

func TestAStepThatTakesTooLong(t *testing.T) {
	a, b, _, first := rolling(t, "[slow, after]", `
  slow: {run: "echo slow >>LOG; sleep 600", limit: 1s}
  after: echo after >>LOG
`)
	b.watch()
	a.passed(first)
	if err := a.promote(first, first); !errors.Is(err, ErrRefused) || !strings.Contains(a.out.String(), "slow: it took more than 1s, so trib stopped it") {
		t.Errorf("%v\n%s", err, a.out)
	}
	if got := a.stepped(); got != "slow\n" {
		t.Errorf("the steps did:\n%s", got)
	}
}

func TestAStepThatWasCutOff(t *testing.T) {
	const steps = `
  release: echo release >>LOG; test -e LOG.ok || sleep 600
`
	t.Run("with trib watch", func(t *testing.T) {
		a, b, _, first := rolling(t, "release", steps)
		stop := b.watch()
		a.passed(first)
		a.asks(first, first)
		eventually(t, "it runs", func() bool { return a.stepped() != "" })
		stop()
		c := &fixture{newTrib(b.repo, b.backend, b.Trib.out), t, b.out, b.log}
		c.watch()
		cutOff(t, a, "trib watch was replaced while release ran")
	})
	t.Run("with its worker", func(t *testing.T) {
		a, b, _, first := rolling(t, "release", steps)
		_, address := pooled(t, b)
		stop := worker(t, a, address, "other=2", 2)
		b.watch()
		a.passed(first)
		a.asks(first, first)
		eventually(t, "it runs", func() bool { return a.stepped() != "" })
		worker(t, a, address, "other=2", 2)
		stop()
		cutOff(t, a, "nobody can tell how it ended")
	})
}

func cutOff(t *testing.T, a *fixture, why string) {
	t.Helper()
	eventually(t, "it is over", func() bool { return a.promoted().Ended != nil })
	if p := a.promoted(); p.State != PromotionStateFailed || !strings.Contains(p.Why, why) {
		t.Errorf("%+v", p)
	}
	time.Sleep(200 * time.Millisecond)
	if got := a.stepped(); got != "release\n" {
		t.Errorf("the steps did:\n%s", got)
	}
}

func TestAStepGoesWhereItsSecretsAre(t *testing.T) {
	a, b, _, first := rolling(t, "release", `
  release: {run: "echo ran >>LOG", secrets: [KEY, ELSEWHERE]}
`)
	_, address := pooled(t, b)
	worker(t, a, address, "other=2", 2)
	b.watch()
	a.passed(first)
	a.asks(first, first)
	eventually(t, "it says what is missing", func() bool {
		return a.promoted().Why == "release waits, because no worker takes release and has KEY, ELSEWHERE"
	})
	job := Job{Step: true, Secrets: []string{"KEY", "ELSEWHERE"}}
	for i, tt := range []struct {
		offer Offer
		job   Job
		want  bool
	}{
		{Offer{Steps: true, Secrets: []string{"ELSEWHERE", "KEY"}}, job, true},
		{Offer{Steps: true, Secrets: []string{"KEY"}}, job, false},
		{Offer{Steps: true}, Job{Step: true}, true},
		{Offer{}, Job{Step: true}, false}, // an older one, which would run it twice
		{Offer{}, Job{}, true},
	} {
		if tt.offer.trusted(tt.job) != tt.want {
			t.Errorf("%d: %+v gets %+v: %v", i, tt.offer, tt.job, !tt.want)
		}
	}
}

// Two releases at once could undo each other's work.
func TestAPromotionWaitsForTheStepBeforeIt(t *testing.T) {
	a, b, _, first := rolling(t, "[one, two]", `
  one: echo "one $TRIB_PROMOTION" >>LOG; while test ! -e LOG.ok; do sleep 0.05; done
  two: echo "two $TRIB_PROMOTION" >>LOG
`)
	b.watch()
	a.passed(first)
	a.asks(first, first)
	eventually(t, "it runs", func() bool { return a.stepped() != "" })
	before := a.promoted()
	a.asks(first, first)
	eventually(t, "the next one waits", func() bool {
		p := a.promoted()
		return p.ID != before.ID && strings.HasPrefix(p.Why, "waits until one has ended")
	})
	if err := os.WriteFile(a.log+".steps.ok", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the next one is done", func() bool { return a.promoted().State == PromotionStateDone })
	next := a.promoted().ID
	if got := a.stepped(); got != "one "+before.ID+"\none "+next+"\ntwo "+next+"\n" {
		t.Errorf("the steps did:\n%s", got)
	}
}

func TestSecretsAreHidden(t *testing.T) {
	job := Job{Step: true, Secrets: []string{"LINES", "LONGER"}}
	for _, chunk := range []int{1, 3, 7, 1000, 1 << 20} {
		var out bytes.Buffer
		m := maskFor(job, &out)
		text := "a first line, a second line too\nfirst line" + strings.Repeat("x", 100<<10) + "second line"
		for rest := text; rest != ""; {
			n := min(chunk, len(rest))
			m.Write([]byte(rest[:n]))
			rest = rest[n:]
		}
		m.flush()
		if want := "a ***, ***\n***" + strings.Repeat("x", 100<<10) + "***"; out.String() != want {
			t.Errorf("in pieces of %d: %d bytes, not %d: %.60q", chunk, out.Len(), len(want), out.String())
		}
	}
	for _, kv := range cleanEnv() {
		if strings.HasPrefix(kv, secretPrefix) {
			t.Errorf("a check gets %s", kv)
		}
	}
}
