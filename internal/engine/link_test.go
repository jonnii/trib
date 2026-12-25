package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/internal/protocol"
)

// CheckNewsThroughThePage makes sure that work lands as soon as the forge says that there is
// some, by a watcher that hardly ever looks for it.
func CheckNewsThroughThePage(t *testing.T, handler func(context.Context, *Trib, string, string) http.Handler) {
	a, b := withForge(t, "")
	const password = "a long enough password"
	page := httptest.NewServer(handler(context.Background(), a.Trib, "main", password))
	t.Cleanup(page.Close)
	if err := b.WatchPage(page.URL, password); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- b.Watch(ctx, "main", "", time.Hour, true) }()
	t.Cleanup(func() { // before the page closes, which waits for what is open
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	eventually(t, "they are connected", func() bool {
		b.page.mu.Lock()
		defer b.page.mu.Unlock()
		return !b.page.alive.IsZero()
	})
	eventually(t, "main is verified", func() bool { return a.sharedTag() == a.remoteMain() })

	hook := func(answer string) int {
		t.Helper()
		a.answers("pulls", answer)
		res, err := http.Post(page.URL+"/hooks/forge", "application/json", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	a.work("work", "x", "")
	a.handOver()
	if code := hook(`{"refused": true}`); code != http.StatusUnauthorized {
		t.Errorf("took what isn't from the forge: %d", code)
	}
	if code := hook("gibberish"); code != http.StatusBadGateway {
		t.Errorf("got %d", code)
	}
	time.Sleep(300 * time.Millisecond)
	if got := a.landed(); got != "" {
		t.Fatalf("%s landed before anyone said that it is there", got)
	}
	if code := hook(`{"news": [{"kind": "pushed", "branch": "work"}]}`); code != http.StatusNoContent {
		t.Errorf("got %d", code)
	}
	eventually(t, "it landed", func() bool { return a.landed() == "work" })
}

// The page is only asked what people decided there once it says that they did, or to be sure.
func TestThePageIsAskedOnceItSaysSo(t *testing.T) {
	asked := 0
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked++
		if asked == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Write([]byte("[]"))
	}))
	defer page.Close()
	asks, err := newPageAsks(page.URL, "a long enough password")
	if err != nil {
		t.Fatal(err)
	}
	p := &promoter{Trib: &Trib{page: newPageLink(asks)}}
	collect := func(want int) {
		t.Helper()
		if p.collect(context.Background(), nil); asked != want {
			t.Errorf("asked %d times, want %d", asked, want)
		}
	}
	p.page.hear(PageNews{})
	collect(1)
	collect(2) // it had no answer
	collect(2)
	p.told = true
	collect(3)
	collect(3)
	p.collected = time.Now().Add(-catchUp)
	collect(4)
	p.page.alive = time.Time{}
	collect(5)
	collect(6)
}

func TestTheForgeStopsTelling(t *testing.T) {
	l := newPageLink(nil)
	if l.quiet() || l.askAfter() != askAgain {
		t.Error("relies on the forge before it said anything")
	}
	l.hear(PageNews{Kind: NewsPushed, Branch: "a"})
	l.hear(PageNews{Kind: NewsPull})
	if l.quiet() || l.askAfter() != 0 {
		t.Error("doesn't look at what is new")
	}
	l.looking()
	l.found([]Event{{Kind: WorkPushed, Branch: "a"}, {Kind: PullOpened, Branch: "a"}, {Kind: StagePassed}})
	if !l.quiet() || l.askAfter() != askSeldom {
		t.Error("keeps looking, though it was told about everything")
	}
	l.found([]Event{{Kind: WorkPushed, Branch: "b"}})
	if l.quiet() {
		t.Error("relies on the forge, which didn't tell about a branch")
	}
	l.hear(PageNews{Kind: adapter.Pushed, Branch: protocol.RequestBranchPrefix("release/next") + "team/b"})
	l.looking()
	l.found([]Event{{Kind: WorkHandedOver, Branch: "team/b"}})
	if !l.quiet() {
		t.Error("doesn't know that a request is about the branch it hands over")
	}
	l.hear(PageNews{Kind: adapter.Pushed, Branch: "b"})
	l.looking()
	l.alive = time.Now().Add(-time.Hour)
	if l.quiet() || l.askAfter() != askAgain {
		t.Error("relies on a page that is gone")
	}
}
