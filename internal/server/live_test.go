package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

// streamRecorder collects what the server flushes to a client.
type streamRecorder struct {
	*httptest.ResponseRecorder
	parts chan string
}

func (w streamRecorder) Flush() {
	w.parts <- w.Body.String()
	w.Body.Reset()
}

func TestPageStream(t *testing.T) {
	events := []engine.Event{
		{N: 1, Kind: engine.WorkStarted, Branch: "work"},
		{N: 2, Kind: engine.WorkPushed, Branch: "work"},
	}
	data, err := json.Marshal(news(events, 1, eventsAtOnce))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, last, event string
	}{
		{name: "fresh", event: "id: 2\nevent: ping\ndata:\n\n"},
		{name: "reconnect", last: "1", event: "id: 2\nevent: happened\ndata: " + string(data) + "\n\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l := newLive()
				ctx, stop := context.WithCancel(t.Context())
				defer stop()
				reqCtx, disconnect := context.WithCancel(t.Context())
				defer disconnect()
				req := httptest.NewRequestWithContext(reqCtx, http.MethodGet, "/live", nil)
				req.Header.Set("Last-Event-ID", tt.last)
				w := streamRecorder{httptest.NewRecorder(), make(chan string, 4)}
				check := func(want string) {
					t.Helper()
					synctest.Wait()
					select {
					case got := <-w.parts:
						if got != want {
							t.Fatalf("got %q, want %q", got, want)
						}
					default:
						t.Fatalf("stream did not send %q", want)
					}
				}
				ready := make(chan struct{})
				done := make(chan struct{})
				h := l.handler(ctx, func(time.Duration) ([]byte, error) {
					select {
					case <-ready:
						return []byte(`{"view":"ready"}`), nil
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				}, func() []engine.Event { return events })
				go func() {
					defer close(done)
					h.ServeHTTP(w, req)
				}()

				check("retry: 2000\n\n")
				close(ready)
				check("event: status\ndata: {\"view\":\"ready\"}\n\n" + tt.event)
				time.Sleep(beatEvery)
				check("event: ping\ndata:\n\n")
				disconnect()
				synctest.Wait()
				select {
				case <-done:
				default:
					t.Fatal("stream still open after disconnect")
				}
			})
		})
	}
}

func TestPageOfEventsHasWhatIsWanted(t *testing.T) {
	events := []engine.Event{
		{N: 1, Kind: engine.WorkPushed, Branch: "fix", Commit: "aaa", Title: "Fix it", By: "Ann"},
		{N: 2, Kind: engine.WorkLanded, Branch: "fix", Commit: "bbb", Title: "Fix it", By: "Ann"},
		{N: 3, Kind: engine.StagePassed, Stage: "fast", Commit: "bbb"},
		{N: 4, Kind: engine.CommitsQuarantined, Commit: "ccc", Commits: []string{"bbb"}},
		{N: 5, Kind: engine.StagePassed, Stage: "fast", Commit: "ccc"},
	}
	for name, c := range map[string]struct {
		want   wanted
		before int64
		got    []int64
	}{
		"everything":       {got: []int64{5, 4, 3, 2, 1}},
		"older":            {before: 3, got: []int64{2, 1}},
		"work":             {want: wanted{work: "fix"}, got: []int64{3, 2, 1}},
		"stage":            {want: wanted{stage: "fast"}, got: []int64{5, 3}},
		"commit":           {want: wanted{commit: "bbb"}, got: []int64{4, 3, 2}},
		"words":            {want: wanted{words: []string{"fix", "ann"}}, got: []int64{2, 1}},
		"words and commit": {want: wanted{words: []string{"fix"}, commit: "bbb"}, got: []int64{2}},
	} {
		got := []int64{}
		for _, e := range pageOfEvents(events, c.before, c.want).Events {
			got = append(got, e.N)
		}
		if !slices.Equal(got, c.got) {
			t.Errorf("%s: got %v, want %v", name, got, c.got)
		}
	}
}

// The page keeps up with trib watch while nobody looks, only less often, and whoever comes then
// doesn't wait.
func TestPageKeepsUpWhileNobodyLooks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLive()
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		var looks atomic.Int64
		look := func(time.Duration) ([]byte, error) { looks.Add(1); return []byte(`{}`), nil }
		none := func() []engine.Event { return nil }
		w := streamRecorder{httptest.NewRecorder(), make(chan string, 16)}
		go l.watcher(ctx, look, none).ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, engine.WatchPath, nil))
		synctest.Wait()
		time.Sleep(quietEvery)
		before := looks.Load()
		for range 10 { // news every second
			l.poke()
			time.Sleep(time.Second)
		}
		if n := looks.Load() - before; n < 2 || n > 3 {
			t.Errorf("looked %d times in 10 seconds of news", n)
		}

		l.poke()
		synctest.Wait()
		before = looks.Load()
		viewer := streamRecorder{httptest.NewRecorder(), make(chan string, 16)}
		go l.handler(ctx, look, none).ServeHTTP(viewer, httptest.NewRequestWithContext(ctx, http.MethodGet, "/live", nil))
		synctest.Wait()
		<-viewer.parts // how soon to connect again
		select {
		case got := <-viewer.parts:
			if got != "event: status\ndata: {}\n\n" {
				t.Errorf("got %q", got)
			}
		default:
			t.Error("had to wait for the status")
		}
		if looks.Load() == before {
			t.Error("the news waits although somebody looks")
		}
		stop()
		synctest.Wait()
	})
}
