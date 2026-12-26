package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/internal/protocol"
)

// The page has an address, and trib watch has none. So trib watch tells the page when there
// is something new in the repository, and keeps a connection open on which the page tells it
// the same. Neither says what is new, because that is in the repository. If one of them
// can't be reached, the other finds out later by looking there.
const (
	// NewsPath is where trib watch tells the page that there is news.
	NewsPath = "/news"
	// WatchPath is where trib watch listens to the page.
	WatchPath = "/watch.jsonl"
	// OutputPath is where trib watch sends what a check prints, and people read it.
	OutputPath = "/output"
)

// PageNews is a line of what the page tells trib watch.
type PageNews struct {
	Kind   string `json:"kind"`             // more can come
	Branch string `json:"branch,omitempty"` // that was pushed to, if that is known
	Tape   string `json:"tape,omitempty"`   // that somebody looks at
}

// Printed is a part of what a check printed, on its way to the page.
type Printed struct {
	Tape string `json:"tape"`
	From int64  `json:"from"`
	Text string `json:"text,omitempty"`
	Gone bool   `json:"gone,omitempty"` // trib watch doesn't have it
}

const (
	NewsNone   = "none"              // it is only still there
	NewsAsked  = "asked"             // somebody asked for a promotion
	NewsOutput = "output"            // somebody looks at what a check prints
	NewsPushed = adapter.Pushed      // the forge says that somebody pushed
	NewsPull   = adapter.PullChanged // the forge says that a pull request changed
)

// ErrNotForge is what the forge's adapter says about something that isn't from the forge.
var ErrNotForge = errors.New("that isn't from the forge")

// ForgeNews has the forge's adapter read what somebody sent to the page.
func (t *Trib) ForgeNews(ctx context.Context, branch string, headers map[string]string, body []byte) ([]PageNews, error) {
	config, err := t.repo.config(t.Here(branch))
	if err != nil {
		return nil, err
	}
	if config.Adapters.Forge == "" {
		return nil, errors.New("trib.yaml names no adapter for the forge")
	}
	var answer adapter.NewsAnswer
	if err := t.repo.askAdapter(ctx, "trib-forge-"+config.Adapters.Forge, adapter.NewsRequest{Version: adapter.Version, Ask: "news", Headers: headers, Body: body}, &answer); err != nil {
		return nil, err
	}
	if answer.Refused {
		return nil, ErrNotForge
	}
	var news []PageNews
	for _, n := range answer.News {
		news = append(news, PageNews{Kind: n.Kind, Branch: n.Branch})
	}
	return news, nil
}

const (
	// pageSilence is how long the page can say nothing before trib watch connects again.
	pageSilence = 45 * time.Second
	// listenAgain is how long trib watch waits before it does that, at first.
	listenAgain = 2 * time.Second
	// catchUp is how often trib watch looks for what it wasn't told about, while it is told
	// about everything else.
	catchUp = 30 * time.Second
	// askSeldom is the same for what an adapter knows.
	askSeldom = 5 * time.Minute
	// toldWithin is how long before a change is found it can have been announced.
	toldWithin = 2 * time.Minute
)

// bell wakes whoever waits for it. Ringing it twice before then does nothing more.
type bell chan struct{}

func (b bell) ring() {
	select {
	case b <- struct{}{}:
	default:
	}
}

// pageLink is trib watch's side of that. A nil one does nothing.
type pageLink struct {
	*pageAsks
	news   bell // there is something for the page
	asked  bell // there is something for whoever promotes
	mutes  bell // there may be something for whoever mutes tests
	pushed bell // there is something for whoever lands work
	seen   bell // the same for whoever writes down what others do
	tapes  *tapes

	mu    sync.Mutex
	alive time.Time // when the page last said something
	// These say whether the forge tells about pushes and pull requests. That only shows once
	// it does, and it ends when trib finds something that it wasn't told about.
	pushes, pulls telling
	sending       map[string]bool // the tapes that go to the page
}

// telling is what trib was told about one kind of news.
type telling struct {
	works bool
	new   bool                 // there is some that nobody has looked at
	about map[string]time.Time // when, by branch; an empty one can be any
}

func (t *telling) hear(branch string) {
	t.works, t.new = true, true
	if t.about == nil {
		t.about = map[string]time.Time{}
	}
	for b, when := range t.about {
		if time.Since(when) > toldWithin {
			delete(t.about, b)
		}
	}
	t.about[branch] = time.Now()
}

// found takes in a change that trib found on a branch.
func (t *telling) found(branch string) {
	told := func(about string) bool {
		when, ok := t.about[about]
		return ok && time.Since(when) <= toldWithin
	}
	if !told(branch) && !told("") {
		t.works = false
	}
}

// connected says that the page can tell trib watch about what happens there.
func (l *pageLink) connected() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return time.Since(l.alive) < pageSilence
}

// quiet says that there is no need to look at the remote, because trib would have been told.
func (l *pageLink) quiet() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.pushes.works && !l.pushes.new && time.Since(l.alive) < pageSilence
}

// unread says that there is news that nobody has looked at.
func (l *pageLink) unread() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.pushes.new
}

// looking says that somebody is about to look at the remote.
func (l *pageLink) looking() {
	if l != nil {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.pushes.new = false
	}
}

// askAfter is how long an answer about pull requests lasts.
func (l *pageLink) askAfter() time.Duration {
	if l == nil {
		return askAgain
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case l.pulls.new:
		l.pulls.new = false
		return 0
	case l.pulls.works && time.Since(l.alive) < pageSilence:
		return askSeldom
	}
	return askAgain
}

// asksPulls says whether an answer about pull requests from some time ago is too old by now.
// Unlike askAfter, it leaves the news for whoever asks.
func (l *pageLink) asksPulls(at time.Time) bool {
	if l == nil {
		return time.Since(at) >= askAgain
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pulls.works && time.Since(l.alive) < pageSilence {
		return l.pulls.new || time.Since(at) >= askSeldom
	}
	return l.pulls.new || time.Since(at) >= askAgain
}

// found takes in events that trib found by looking.
func (l *pageLink) found(events []Event) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, e := range events {
		switch e.Kind {
		case WorkStarted, WorkPushed, WorkHandedOver, WorkDropped:
			l.pushes.found(e.Branch)
		case PullOpened, PullReviewed, PullClosed:
			l.pulls.found(e.Branch)
		}
	}
}

// nudged returns what rings when there is something new to land. Nobody rings it without a page.
func (l *pageLink) nudged() bell {
	if l == nil {
		return nil
	}
	return l.pushed
}

// tell lets the page know that there is something new in the repository.
func (l *pageLink) tell() {
	if l != nil {
		l.news.ring()
	}
}

// start talks with the page until ctx is cancelled. The returned function waits for the end.
func (l *pageLink) start(ctx context.Context) (wait func()) {
	if l == nil {
		return func() {}
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-l.news:
			}
			req, err := l.request(ctx, http.MethodPost, NewsPath)
			if err != nil {
				continue
			}
			// If this fails, the page finds out by itself.
			if res, err := pageClient.Do(req); err == nil {
				res.Body.Close()
			}
		}
	})
	wg.Go(func() {
		wait := listenAgain
		for ctx.Err() == nil {
			if l.listen(ctx) {
				wait = listenAgain
			}
			select {
			case <-ctx.Done():
			case <-time.After(wait):
			}
			wait = min(wait*2, time.Minute)
		}
	})
	return wg.Wait
}

// streamClient has no time limit, since what the page says has no end.
var streamClient = &http.Client{CheckRedirect: pageClient.CheckRedirect}

// listen hears what the page says until the connection ends, and reports whether there was
// one. A page that is older than this has no such address.
func (l *pageLink) listen(ctx context.Context) (heard bool) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	silence := time.AfterFunc(pageSilence, cancel)
	defer silence.Stop()
	req, err := l.request(ctx, http.MethodGet, WatchPath)
	if err != nil {
		return false
	}
	res, err := streamClient.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return false
	}
	for lines := bufio.NewScanner(res.Body); lines.Scan(); {
		var n PageNews
		if err := json.Unmarshal(lines.Bytes(), &n); err != nil {
			return heard
		}
		silence.Reset(pageSilence)
		heard = true
		if n.Kind == NewsOutput {
			l.print(ctx, n.Tape)
		}
		l.hear(n)
	}
	return heard
}

func (l *pageLink) hear(n PageNews) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.alive = time.Now()
	switch n.Kind {
	case NewsAsked:
		l.asked.ring()
		l.mutes.ring()
		return
	case NewsPushed:
		l.pushes.hear(protocol.RequestedBranch(n.Branch))
	case NewsPull:
		l.pulls.hear(n.Branch)
	default:
		return
	}
	l.pushed.ring()
	l.seen.ring()
}

const (
	// printEvery is how often a tape's news goes to the page at most, and printBeat how
	// often there is a message without any, to find out whether somebody still looks.
	printEvery = 500 * time.Millisecond
	printBeat  = 10 * time.Second
)

// print sends the page what a check printed and goes on with what it prints, until nobody
// looks at that any more. The page asks again if it stops hearing about it.
func (l *pageLink) print(ctx context.Context, id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.sending[id] {
		return
	}
	if l.sending == nil {
		l.sending = map[string]bool{}
	}
	l.sending[id] = true
	go func() {
		defer func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			delete(l.sending, id)
		}()
		tape := l.tapes.find(id)
		if tape == nil {
			l.post(ctx, OutputPath, Printed{Tape: id, Gone: true})
			return
		}
		for at := int64(0); ; {
			text, from, to, more := tape.Since(at)
			if !l.post(ctx, OutputPath, Printed{Tape: id, From: from, Text: text}) {
				return
			}
			at = to
			select {
			case <-ctx.Done():
				return
			case <-more:
				pause(ctx, printEvery)
			case <-time.After(printBeat):
			}
		}
	}()
}

// post says whether the page took something in.
func (l *pageLink) post(ctx context.Context, path string, what any) bool {
	data, err := json.Marshal(what)
	if err != nil {
		return false
	}
	req, err := l.request(ctx, http.MethodPost, path)
	if err != nil {
		return false
	}
	req.Body, req.ContentLength = io.NopCloser(bytes.NewReader(data)), int64(len(data))
	res, err := pageClient.Do(req)
	if err != nil {
		return false
	}
	res.Body.Close()
	return res.StatusCode == http.StatusNoContent
}

func newPageLink(asks *pageAsks) *pageLink {
	return &pageLink{pageAsks: asks, tapes: &tapes{}, news: make(bell, 1), asked: make(bell, 1), mutes: make(bell, 1), pushed: make(bell, 1), seen: make(bell, 1)}
}

// recentFetch lets background polls share Watch's last fetch. While the
// page is reporting changes, a periodic catch-up is enough.
func (l *pageLink) recentFetch(repo Repo, every time.Duration) bool {
	return repo.fetchedWithin(2*every) || l.quiet() && repo.fetchedWithin(catchUp)
}
