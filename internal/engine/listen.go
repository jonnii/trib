package engine

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// Commands that wait can listen to the page instead of asking the remote every few seconds.
// The page only says that something happened, and what that was still comes from the
// repository. So without a page, or if it can't be reached, they go on as before.

const (
	// ChangesPath is where the page says that something happened, to whoever waits for it.
	ChangesPath = "/changes.jsonl"
	// PageVariable is the environment variable with the page's address, for that.
	PageVariable = "TRIB_PAGE"
	// NewsTokenVariable holds what they show the page. It opens nothing else there, so an
	// agent that has it can't promote anything, as it could with the page's password.
	NewsTokenVariable = "TRIB_NEWS_TOKEN"
)

// Latest is a line of what the page says.
type Latest struct {
	// N is the number of the last event that matters. If it is the same as in the line
	// before, the page is only still there.
	N int64 `json:"n"`
}

// changesTogether is how long to wait for more to happen before asking what it was.
const changesTogether = time.Second

// ear hears from the page that something happened. A nil one never does.
type ear struct {
	bell bell // rings when something happened, and when it starts or stops to hear

	mu    sync.Mutex
	hears bool
}

// newsFrom is a page to listen to, and what it wants to see for that.
type newsFrom struct{ page, token string }

// NewsFrom makes commands that wait listen to a page. It is empty if there is none.
func (t *Trib) NewsFrom(page, token string) { t.news = newsFrom{page, token} }

// hearChanges connects to the page to listen to, if there is one, until ctx is cancelled. It hears about one branch's work, or about everything if work is empty.
func (t *Trib) hearChanges(ctx context.Context, branch, work string) *ear {
	if t.news.page == "" || isHotfixBranch(branch) { // the page only knows about its own branch
		return nil
	}
	address, err := pageAddress(t.news.page)
	if err != nil {
		fmt.Fprintf(t.out, "%s %v, so this asks %s for news\n", PageVariable, err, remoteName)
		return nil
	}
	address += ChangesPath + "?" + url.Values{"on": {branch}, "work": {work}}.Encode()
	e := &ear{bell: make(bell, 1)}
	go func() {
		wait, told := listenAgain, false
		for ctx.Err() == nil {
			heard, refused := e.hear(ctx, address, t.news.token)
			if e.set(false) {
				wait = listenAgain
			}
			if refused != "" && !heard && !told {
				told = true
				fmt.Fprintf(t.out, "the page answered %s, so this asks %s for news\n", refused, remoteName)
			}
			pause(ctx, wait)
			wait = min(wait*2, time.Minute)
		}
	}()
	return e
}

// set says whether that changed.
func (e *ear) set(hears bool) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.hears == hears {
		return false
	}
	e.hears = hears
	e.bell.ring()
	return true
}

// hear listens until the connection ends. Refused is what the page answered instead.
func (e *ear) hear(ctx context.Context, address, token string) (heard bool, refused string) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	silence := time.AfterFunc(pageSilence, cancel)
	defer silence.Stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return false, ""
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := streamClient.Do(req)
	if err != nil {
		return false, ""
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return false, res.Status
	}
	last := int64(-1)
	for lines := bufio.NewScanner(res.Body); lines.Scan(); {
		var c Latest
		if err := json.Unmarshal(lines.Bytes(), &c); err != nil {
			return heard, "something else"
		}
		silence.Reset(pageSilence)
		if e.set(true); c.N != last {
			e.bell.ring()
		}
		heard, last = true, c.N
	}
	return heard, ""
}

// pause waits until there may be something new. That is after some time if the page can't
// say so. Otherwise it is once the page does, or much later, in case it missed something.
func (e *ear) pause(ctx context.Context, every time.Duration) {
	if e == nil {
		pause(ctx, every)
		return
	}
	for start := time.Now(); ; {
		e.mu.Lock()
		hears := e.hears
		e.mu.Unlock()
		limit := every
		if hears {
			limit = catchUp
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(limit - time.Since(start)):
			return
		case <-e.bell:
			e.mu.Lock()
			still := e.hears
			e.mu.Unlock()
			if still {
				pause(ctx, min(every, changesTogether)-time.Since(start))
				return
			}
		}
	}
}
