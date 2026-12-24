package engine

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

// asideBackend never answers what nobody waits for.
type asideBackend struct{ Backend }

func (b asideBackend) Run(ctx context.Context, job Job, out io.Writer) (Result, error) {
	if job.Aside {
		<-ctx.Done()
		return Result{}, ctx.Err()
	}
	return b.Backend.Run(ctx, job, out)
}

func (f *fixture) request(branch string) Request {
	for _, r := range f.queued().Requests {
		if r.Branch == branch {
			return r
		}
	}
	return Request{}
}

func TestOtherWorkIsCheckedWhileTheEnvironmentIs(t *testing.T) {
	a, b := twoMachines(t)
	if err := b.run(); err != nil {
		t.Fatal(err)
	}
	b.backend = asideBackend{b.backend}
	a.work("bad", "broken", "")
	a.handOver()
	stop := b.watch()
	eventually(t, "it is set aside", func() bool { return a.request("bad").State == QueueStateHeld })
	if r := a.request("bad"); len(r.Checks) != 1 || !strings.HasSuffix(r.Why, makingSure) {
		t.Errorf("held = %+v", r)
	}
	a.git("switch", "-q", "main")
	a.work("good", "fine", "")
	a.handOver()
	// The same check passes for that, so it isn't the environment.
	eventually(t, "the other lands", func() bool { return strings.Contains(a.files(), "fine") })
	eventually(t, "it is handed back", func() bool { return a.request("bad").State == QueueStateReturned })
	stop()
	if r := a.request("bad"); strings.Contains(r.Why, "environment") || len(r.Checks) != 1 {
		t.Errorf("returned = %+v", r)
	}
}

func TestWithdrawnWorkIsNotHandedBack(t *testing.T) {
	a, b := twoMachines(t)
	if err := b.run(); err != nil {
		t.Fatal(err)
	}
	b.backend = asideBackend{b.backend}
	a.work("bad", "broken", "")
	a.handOver()
	stop := b.watch()
	eventually(t, "it is set aside", func() bool { return a.request("bad").State == QueueStateHeld })
	a.git("rm", "-q", "broken")
	a.git("commit", "-q", "-m", "mend it")
	if err := a.land(); err != nil {
		t.Errorf("%v\n%s", err, b.out)
	}
	stop()
	if strings.Contains(b.out.String(), "handed back") {
		t.Errorf("got:\n%s", b.out)
	}
}

const quickAndSlow = `checks:
  quick:
    run: test ! -e broken
  slow:
    run: test ! -e wait || sleep 60
stages:
  - name: fast
    checks: [slow, quick]
`

func TestAFailureStopsSlowerChecks(t *testing.T) {
	a, b := healing(t, quickAndSlow)
	b.reverts, b.grace = false, 100*time.Millisecond
	a.work("bad", "broken", "")
	a.write("wait", "")
	a.git("commit", "-q", "-m", "slow")
	a.handOver()
	stop := b.watch()
	eventually(t, "it is handed back", func() bool { return a.request("bad").State == QueueStateReturned })
	stop()
	if r := a.request("bad"); strings.Join(r.Checks, " ") != "quick" || !strings.Contains(r.Why, "trib stopped slow early") {
		t.Errorf("returned = %+v", r)
	}
}

func TestAFlukeThatStoppedOtherChecksIsNotHandedBack(t *testing.T) {
	flag := t.TempDir() + "/failed"
	a, b := healing(t, `checks:
  quick:
    run: test ! -e fluke || test -e `+flag+` || { touch `+flag+`; exit 1; }
  slow:
    run: test ! -e fluke || { sleep 2; echo slow >> LOG; }
stages:
  - name: fast
    checks: [slow, quick]
`)
	b.reverts, b.grace = false, 10*time.Millisecond
	b.clean = true // nothing is kept, so a check doesn't try again by itself
	a.work("work", "fluke", "")
	a.handOver()
	stop := b.watch()
	eventually(t, "it lands", func() bool { return strings.Contains(a.files(), "fluke") })
	stop()
	if ran := a.ran(); ran != "slow" {
		t.Errorf("ran %q, want slow to finish once", ran)
	}
	if !strings.Contains(b.out.String(), "stop  slow") || strings.Contains(b.out.String(), "handed back") {
		t.Errorf("got:\n%s", b.out)
	}
}

func TestWorkOnTopOfWhatFailedWaitsWithIt(t *testing.T) {
	a, b := twoMachines(t)
	if err := b.run(); err != nil {
		t.Fatal(err)
	}
	b.backend = asideBackend{b.backend}
	a.work("parent", "broken", "")
	a.handOver()
	stop := b.watch()
	eventually(t, "it is set aside", func() bool { return a.request("parent").State == QueueStateHeld })
	a.git("switch", "-q", "-c", "child", "parent")
	a.write("fine", "")
	a.git("rm", "-q", "broken") // so it would pass, and bring its parent along
	a.git("commit", "-q", "-m", "mend it")
	a.handOver()
	eventually(t, "the child waits", func() bool { return a.request("child").State == QueueStateHeld })
	stop()
	if strings.Contains(a.files(), "fine") {
		t.Errorf("the child landed:\n%s", b.out)
	}
}
