package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/adapter"
)

// The first commit ran everywhere before this project added its hooks.
func withPromotionHooks(t *testing.T) (a, b *fixture, staging, prod *host, first, next string) {
	t.Helper()
	a, b, staging, prod, first = withDeploys(t)
	b.earlyRun("fast", "staging", "production")
	a.write("trib.yaml", strings.TrimSpace(a.git("show", "HEAD:trib.yaml"))+"\n    promotion: {required: [review], advisory: [warn]}\n")
	next = a.pushed("add-policy")
	staging.running.Store(next)
	b.earlyRun("fast", "staging")
	b.answers("warn", `{"passed":false,"reason":"inspect the diff"}`)
	return
}

func TestPromotionHooksRefuseDirectRequests(t *testing.T) {
	a, b, _, _, first, next := withPromotionHooks(t)
	b.answers("review", `{"passed":false,"reason":"QA declined"}`)
	if m := a.preview(next); m.Refused == "" || m.Verification != VerificationVerified {
		t.Fatalf("no hook result yet: %+v", m)
	}
	stop := b.watch()
	eventually(t, "both hooks answered", func() bool {
		m := a.preview(next)
		return strings.Contains(m.Refused, "QA declined") && slices.Contains(m.Look, "warn (advisory) failed — inspect the diff")
	})
	env := a.stage("production").Environment
	if env.Refused != a.refusal(next) || len(env.Hooks) != 2 || env.Hooks[0].State != "failed" {
		t.Fatalf("status disagrees with the preview: %+v", env)
	}
	data, err := os.ReadFile(filepath.Join(b.repo.Dir, ".git", "asked-review"))
	var req adapter.PromotionRequest
	if err != nil || json.Unmarshal(data, &req) != nil || req.Version != adapter.Version || req.Event != "promotion" ||
		req.Stage != "production" || req.Commit != next || req.From != first || req.Branch != "main" || req.Config != a.git("rev-parse", "HEAD:trib.yaml") {
		t.Fatalf("request %s, %v", data, err)
	}
	stop()
	// A restarted watcher sees the refusal even if the hook changes its mind.
	b.answers("review", `{"passed":true}`)
	a.push("unrelated")
	id, err := a.ask(t.Context(), "production", Ask{From: first, Commit: next, Time: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	defer b.watch()()
	eventually(t, "watcher denies the direct request", func() bool {
		p := a.promoted()
		return p.ID == id && p.State == PromotionStateRefused && strings.Contains(p.Why, "QA declined")
	})
	if _, err := os.Stat(filepath.Join(b.repo.Dir, ".git", "asked-deploy")); !os.IsNotExist(err) {
		t.Fatal("the adapter was called")
	}
}

func TestPromotionHooksRetryAndApprove(t *testing.T) {
	a, b, _, prod, first, next := withPromotionHooks(t)
	b.answers("review", `{"pending":true,"reason":"waiting for QA"}`)
	b.events = newRecorder(b.repo, "main")
	p := &promoter{Trib: b.Trib, branch: "main"}
	round := func() {
		t.Helper()
		if err := p.round(t.Context(), 0); err != nil {
			t.Fatal(err)
		}
		p.hooks.wg.Wait()
	}
	retry := func(answer string) {
		t.Helper()
		b.answers("review", answer)
		rep, err := b.repo.promotions("production")
		if err != nil {
			t.Fatal(err)
		}
		rep.Reviews[0].Hooks[0].Checked = time.Now().Add(-hookRetry)
		if err := p.report(t.Context(), Stage{Name: "production"}, rep); err != nil {
			t.Fatal(err)
		}
		round()
		round()
	}
	round()
	round()
	if why := a.refusal(next); !strings.Contains(why, "review pending") {
		t.Fatalf("pending: %q", why)
	}
	b.answers("review", `{"passed":true}`)
	round()
	round()
	if !strings.Contains(a.refusal(next), "pending") {
		t.Fatal("asked again before the retry interval")
	}
	retry("no answer")
	if why := a.refusal(next); !strings.Contains(why, "unanswered") {
		t.Fatalf("unanswered: %q", why)
	}
	retry(`{"passed":true}`)
	if m := a.preview(next); !m.Candidate || m.Refused != "" || m.Hooks[1].State != "failed" || !m.Hooks[1].Advisory {
		t.Fatalf("an advisory failure blocked promotion: %+v", m)
	}
	if _, err := a.ask(t.Context(), "production", Ask{From: first, Commit: next, Time: time.Now()}); err != nil {
		t.Fatal(err)
	}
	b.deploying("deployed")
	prod.running.Store(next)
	round()
	if got := a.promoted(); got.State != PromotionStateDone || got.Review == nil || got.Review.Hooks[0].State != "passed" {
		t.Fatalf("deployment: %+v", got)
	}
}

func TestPromotionHooksAreSpecificToTheChange(t *testing.T) {
	a, b, staging, prod, first, next := withPromotionHooks(t)
	b.answers("review", `{"passed":true}`)
	stop := b.watch()
	eventually(t, "the first change qualifies", func() bool { return a.refusal(next) == "" })
	stop()
	later := a.pushed("later")
	staging.running.Store(later)
	b.earlyRun("fast", "staging")
	if a.refusal(later) == "" || a.refusal(next) != "" {
		t.Fatal("a new candidate inherited a pass or displaced an earlier decision")
	}
	prod.running.Store(later)
	b.earlyRun("production")
	b.answers("review", `{"passed":false,"reason":"rollback denied"}`)
	if _, err := a.ask(t.Context(), "production", Ask{From: later, Commit: next, Time: time.Now()}); err != nil {
		t.Fatal(err)
	}
	stop = b.watch()
	eventually(t, "changing the running version needs a new review", func() bool {
		return strings.Contains(a.promoted().Why, "rollback denied")
	})
	stop()
	prod.running.Store(first)
	b.earlyRun("production")
	b.answers("review", `{"passed":true}`)
	stop = b.watch()
	eventually(t, "the newer target qualifies", func() bool { return a.refusal(later) == "" })
	stop()
	a.write("trib.yaml", a.git("show", "HEAD:trib.yaml")+"\n# changed policy\n")
	a.push("changed")
	if a.refusal(later) == "" {
		t.Fatal("the old policy supplied the decision")
	}
}

func TestPromotionHooksScopeCandidatesToTheDestination(t *testing.T) {
	a, b, staging, _, _ := withDeploys(t)
	b.earlyRun("fast", "staging", "production")
	const policy = "\n    promotion: {required: [review]}"
	config := strings.ReplaceAll(a.git("show", "HEAD:trib.yaml"), "    environment:", policy+"\n    environment:")
	a.write("trib.yaml", config+"\n")
	next := a.pushed("review at each destination")
	b.earlyRun("fast")
	b.answers("review", "true")
	stop := b.watch()
	eventually(t, "staging accepts the change", func() bool {
		m, err := a.PreviewPromotion(t.Context(), PromoteOptions{Branch: "main", Stage: "staging", Commit: next})
		return err == nil && m.Candidate && len(m.Hooks) == 1 && m.Hooks[0].State == "passed"
	})
	stop()
	staging.running.Store(next)
	b.earlyRun("staging")
	b.answers("review", "false")
	defer b.watch()()
	eventually(t, "production needs its own approval", func() bool {
		m := a.preview(next)
		return !m.Candidate && m.Verification == VerificationVerified && m.Refused == "review failed"
	})
}
