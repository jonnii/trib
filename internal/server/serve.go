package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"net/http"
	"os"

	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jonnii/trib/internal/engine"
	"github.com/jonnii/trib/internal/httpx"
)

//go:embed web
var web embed.FS

// refreshEvery limits how often viewers can make trib ask the remote for news.
const refreshEvery = 3 * time.Second

// healthEvery is the same for people without the password.
const healthEvery = 30 * time.Second

// versionMark is where index.html says which version of the page it belongs to.
const versionMark = `data-version=""`

// personMark is where it says who looks at it, if they signed in.
const personMark = `data-person=""`

func signedInAs(index []byte, v visitor) []byte {
	if !v.verified {
		return index
	}
	mark := `data-person="` + html.EscapeString(v.name) + `"`
	if v.can < mayPromote {
		mark += " data-looks"
	}
	return bytes.Replace(index, []byte(personMark), []byte(mark), 1)
}

// pageVersion tells versions of the page apart by its files, so that a release that changed
// none of them isn't a new one.
func pageVersion(files fs.FS) (string, error) {
	sum := sha256.New()
	err := fs.WalkDir(files, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(files, path)
		fmt.Fprintf(sum, "%s %d\n%s", path, len(data), data)
		return err
	})
	return hex.EncodeToString(sum.Sum(nil))[:16], err
}

// Serve shows a branch on a web page until ctx is cancelled. It only reads, and
// keeps what people decide there for the trib watch that asks for it.
// Without a password, it only listens to this machine. signIn names the adapter that people
// sign in with, if they don't all use that password.
func Serve(ctx context.Context, t *engine.Trib, out io.Writer, branch, addr, password, signIn string, hosted bool) error {
	if err := httpx.CheckPassword(password, engine.PasswordVariable); err != nil {
		return err
	}
	var tokens map[string]string
	if !hosted {
		var err error
		if tokens, err = readTokens(password); err != nil {
			return err
		}
	}
	listener, err := httpx.Listen(addr, password, engine.PasswordVariable)
	if err != nil {
		return err
	}
	var who *people
	if signIn != "" {
		if who, err = openPeople(ctx, t, signIn, password, hosted); err != nil {
			listener.Close()
			return err
		}
	}
	srv := &http.Server{
		Handler:        handler(ctx, t, branch, password, tokens, hosted, who),
		ReadTimeout:    5 * time.Second,
		IdleTimeout:    httpx.IdleTimeout,
		MaxHeaderBytes: httpx.MaxHeaderBytes,
	}
	defer context.AfterFunc(ctx, func() { srv.Close() })()
	fmt.Fprintf(out, "showing %s at http://%s\n", branch, listener.Addr())
	if err := srv.Serve(listener); ctx.Err() == nil {
		return err
	}
	return nil
}

// readTokens returns the secrets that each open one path for reading, by path.
func readTokens(password string) (map[string]string, error) {
	tokens := map[string]string{}
	for path, variable := range map[string]string{"/metrics": engine.MetricsTokenVariable, engine.ChangesPath: engine.NewsTokenVariable} {
		token := os.Getenv(variable)
		// Without a password, the page is only for this machine. It may still have a token for
		// another page, to listen to that.
		if token == "" || password == "" && variable == engine.NewsTokenVariable {
			continue
		}
		if password == "" || len(token) < httpx.MinSecretLength {
			return nil, fmt.Errorf("%s requires %s and a token of at least %d characters", variable, engine.PasswordVariable, httpx.MinSecretLength)
		}
		tokens[path] = token
	}
	return tokens, nil
}

// Files are the ones that the page is made of.
func Files() fs.FS {
	files, err := fs.Sub(web, "web")
	if err != nil {
		panic(err) // the files are built in
	}
	return files
}

// Handler answers for the page.
func Handler(ctx context.Context, t *engine.Trib, branch, password string) http.Handler {
	return handler(ctx, t, branch, password, nil, false, nil)
}

// If a page is hosted, trib host has the list of projects two levels above it. Tokens each
// open one path, for reading.
func handler(ctx context.Context, t *engine.Trib, branch, password string, tokens map[string]string, hosted bool, who *people) http.Handler {
	files := Files()
	version, err := pageVersion(files)
	if err != nil {
		panic(err)
	}
	index, err := fs.ReadFile(files, "index.html")
	if err != nil {
		panic(err)
	}
	index = bytes.Replace(index, []byte(versionMark), []byte(`data-version="`+version+`"`), 1)
	var (
		live  = newLive()
		mu    sync.Mutex
		last  time.Time
		reply struct {
			*engine.Snapshot
			BatchChecks map[string][]engine.CheckStatus `json:"batchChecks,omitempty"`
			Problem     string                          `json:"problem,omitempty"` // why the snapshot is old or missing
			// Page is the version of the page that trib serve has now. An open tab compares
			// it with its own.
			Page string `json:"page"`
			// Hosted says that this is one of several projects.
			Hosted bool `json:"hosted,omitempty"`
			// Promotes says that somebody can promote from the page, because trib watch
			// asks it. Asked is what they did that trib watch hasn't said anything about.
			Promotes bool              `json:"promotes,omitempty"`
			Asked    []engine.StageAsk `json:"asked,omitempty"`
		}
		decided desk
		past    struct {
			of   string // the commit and event that it goes up to
			data []byte
		}
	)
	reply.Page, reply.Hosted = version, hosted
	happened := func() []engine.Event {
		events, err := t.Events(branch)
		if err != nil {
			return nil // the status has the problem too
		}
		return events
	}
	// refresh needs mu.
	refresh := func(oldest time.Duration) {
		if time.Since(last) >= oldest {
			// Not the request's context, because others may be waiting for this too.
			s, err := t.Snapshot(ctx, branch)
			if err == nil {
				err = t.MeasureDials(branch, s)
			}
			if err != nil {
				reply.Problem = err.Error()
			} else {
				reply.Snapshot, reply.Problem = s, ""
				reply.BatchChecks = batchChecks(s.Queue, happened)
			}
			last = time.Now()
		}
	}
	// status is what the page draws.
	status := func(oldest time.Duration) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		refresh(oldest)
		reply.Promotes, reply.Asked = decided.open(), decided.waiting(reply.Snapshot)
		return json.Marshal(reply)
	}
	// history is what the charts behind the dials show. It is only read again once something
	// happened.
	history := func() ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		refresh(refreshEvery)
		if reply.Snapshot == nil || len(reply.Commits) == 0 {
			return nil, errors.New("there is no history yet")
		}
		of := reply.Commits[0].SHA
		if all := happened(); len(all) > 0 {
			of = fmt.Sprint(of, all[len(all)-1].N)
		}
		if past.of != of {
			h, err := t.History(branch, reply.Commits[0].SHA)
			if err != nil {
				return nil, err
			}
			data, err := json.Marshal(h)
			if err != nil {
				return nil, err
			}
			past.of, past.data = of, data
		}
		return past.data, nil
	}
	mux := http.NewServeMux()
	var metrics landingHistogram
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		metrics.mu.Lock()
		mu.Lock()
		refresh(refreshEvery)
		snapshot, problem := reply.Snapshot, reply.Problem
		mu.Unlock()
		if problem != "" || snapshot == nil || metrics.update(t, snapshot.Commits) != nil {
			metrics.mu.Unlock()
			http.Error(w, "metrics unavailable", http.StatusServiceUnavailable)
			return
		}
		var body strings.Builder
		writeMetrics(&body, snapshot, &metrics)
		metrics.mu.Unlock()
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		io.WriteString(w, body.String())
	})
	mux.Handle("GET /live", live.handler(ctx, status, happened))
	mux.Handle("GET "+engine.ChangesPath, live.changes(ctx, branch, status, happened))
	mux.HandleFunc("GET /events.json", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		refresh(refreshEvery)
		mu.Unlock()
		before, _ := strconv.ParseInt(r.FormValue("before"), 10, 64)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(pageOfEvents(happened(), before, wanted{
			words: strings.Fields(strings.ToLower(r.FormValue("find"))),
			work:  r.FormValue("work"), commit: r.FormValue("commit"), stage: r.FormValue("stage"), run: r.FormValue("run")}))
	})
	mux.HandleFunc("GET /history.json", func(w http.ResponseWriter, _ *http.Request) {
		data, err := history()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(data)
	})
	mux.HandleFunc("GET /away.json", func(w http.ResponseWriter, r *http.Request) {
		from, err := time.Parse(time.RFC3339, r.FormValue("from"))
		to, err2 := time.Parse(time.RFC3339, r.FormValue("to"))
		if err != nil || err2 != nil {
			http.Error(w, "from and to have to be times", http.StatusBadRequest)
			return
		}
		mu.Lock()
		refresh(refreshEvery)
		snapshot := reply.Snapshot
		mu.Unlock()
		away, err := t.Away(branch, snapshot, from, to)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(away)
	})
	mux.HandleFunc("GET "+engine.WatchPath, live.watcher)
	mux.HandleFunc("POST "+engine.NewsPath, func(w http.ResponseWriter, _ *http.Request) {
		live.poke()
		w.WriteHeader(http.StatusNoContent)
	})
	printed := newOutputs(live)
	mux.HandleFunc("GET "+engine.OutputPath, printed.follow(ctx))
	mux.Handle("POST "+engine.OutputPath, http.NewCrossOriginProtection().Handler(http.HandlerFunc(printed.take)))
	mux.Handle("GET /", http.FileServerFS(files))
	addViews(mux, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(signedInAs(bytes.ReplaceAll(index, []byte(`="./`), []byte(`="`+toRoot(r.URL.EscapedPath()))), visitorOf(r)))
	})
	mux.HandleFunc("GET /status.json", func(w http.ResponseWriter, _ *http.Request) {
		data, err := status(refreshEvery)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(data)
	})
	mux.HandleFunc("GET /manifest.json", func(w http.ResponseWriter, r *http.Request) {
		m, err := t.Manifest(t.Here(branch), r.FormValue("stage"), r.FormValue("commit"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(m)
	})
	mux.HandleFunc("GET /releases.json", func(w http.ResponseWriter, r *http.Request) {
		most, err := strconv.Atoi(r.FormValue("most"))
		if err != nil || most < 1 {
			http.Error(w, "most has to say how many", http.StatusBadRequest)
			return
		}
		mu.Lock()
		refresh(refreshEvery)
		mu.Unlock()
		releases, err := t.Releases(t.Here(branch), r.FormValue("stage"), most)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(releases)
	})
	mux.HandleFunc("GET /diff.txt", func(w http.ResponseWriter, r *http.Request) {
		diff, err := t.Diff(r.Context(), t.Here(branch), r.FormValue("from"), r.FormValue("to"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprint(w, diff)
	})
	mux.HandleFunc("GET "+engine.AskedPath, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(decided.take())
	})
	// The browser adds the password by itself, so another site could send this along.
	sameSite := http.NewCrossOriginProtection()
	mux.Handle("POST /promote", sameSite.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var a engine.StageAsk
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&a); err != nil {
			http.Error(w, "that isn't a promotion", http.StatusBadRequest)
			return
		}
		if !decided.open() {
			http.Error(w, "trib watch isn't asking this page what to promote", http.StatusConflict)
			return
		}
		m, err := t.Manifest(t.Here(branch), a.Stage, a.Commit)
		switch {
		case err != nil:
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		case m.To.SHA != a.Commit: // the page always says it in full
			http.Error(w, "that isn't a full commit hash", http.StatusBadRequest)
			return
		case m.Refused != "":
			http.Error(w, m.Refused, http.StatusConflict)
			return
		case m.From != a.From:
			http.Error(w, a.Stage+" changed since you looked, so look again", http.StatusConflict)
			return
		}
		decided.put(a.Stage, engine.Ask{Commit: a.Commit, From: a.From, By: askedBy(r), Time: time.Now().UTC()})
		live.poke()
		live.tell(engine.PageNews{Kind: engine.NewsAsked})
		w.WriteHeader(http.StatusAccepted)
	})))
	// These answer without a password, so that a stage's checks need no secrets.
	// They say nothing about what is in the repository.
	open := http.NewServeMux()
	open.HandleFunc("GET /version", func(w http.ResponseWriter, _ *http.Request) {
		v := engine.Version()
		if v == "" {
			http.Error(w, "unknown", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(w, v)
	})
	open.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if refresh(healthEvery); reply.Problem != "" {
			http.Error(w, "can't read the repository", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(w, "ok")
	})
	open.HandleFunc("POST /hooks/forge", live.forge(func(ctx context.Context, headers map[string]string, body []byte) ([]engine.PageNews, error) {
		return t.ForgeNews(ctx, branch, headers, body)
	}))
	if who != nil {
		who.add(open, password)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, pattern := open.Handler(r); pattern != "" && password != "" {
			httpx.PageHeaders(w.Header(), "'none'")
			open.ServeHTTP(w, r)
			return
		}
		if password != "" {
			token := tokens[r.URL.Path]
			reads := token != "" && r.Method == "GET" && httpx.SameSecret(r.Header.Get("Authorization"), "Bearer "+token)
			if who != nil && !reads {
				httpx.PageHeaders(w.Header(), "'none'")
				who.let(w, r, password, mux)
				return
			}
			if _, given, _ := r.BasicAuth(); !reads && !httpx.SameSecret(given, password) {
				httpx.RequirePassword(w)
				return
			}
		} else if !httpx.LoopbackHost(r.Host) {
			// Another site can point its own name at this machine to read the page
			// through a visitor's browser, but the browser still says which name it used.
			http.Error(w, "unknown host", http.StatusForbidden)
			return
		}
		httpx.PageHeaders(w.Header(), "'none'")
		if _, pattern := open.Handler(r); pattern != "" {
			open.ServeHTTP(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// askedBy says who decided something on the page, for people who read it later.
func askedBy(r *http.Request) string {
	v, how := visitorOf(r), " on the page"
	who, _, _ := r.BasicAuth()
	if v.verified {
		who = v.name
	} else if v.can != mayNothing { // others are signed in, and this is only what somebody typed
		how += ", with the password"
	}
	if who = strings.Join(strings.Fields(who), " "); who == "" {
		who = "somebody"
	}
	if len(who) > 60 {
		who = who[:60]
	}
	return strings.ToValidUTF8(who, "") + how
}

// collectedWithin is how recently trib watch has to have asked the page for the page to
// let people promote. Otherwise nothing would come of it.
const collectedWithin = time.Minute

// desk holds what people decided on the page until trib watch has collected it.
type desk struct {
	mu        sync.Mutex
	asks      map[string]engine.Ask // by stage
	collected time.Time
}

func (d *desk) open() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return time.Since(d.collected) < collectedWithin
}

func (d *desk) take() []engine.StageAsk {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.collected = time.Now()
	asks := []engine.StageAsk{}
	for stage, a := range d.asks {
		if time.Since(a.Time) > engine.AskFresh {
			delete(d.asks, stage)
			continue
		}
		asks = append(asks, engine.StageAsk{Stage: stage, Ask: a})
	}
	return asks
}

// waiting returns what a snapshot says nothing about yet.
func (d *desk) waiting(s *engine.Snapshot) (asks []engine.StageAsk) {
	if s == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, stage := range s.Stages {
		a, ok := d.asks[stage.Name]
		if e := stage.Environment; ok && e != nil && time.Since(a.Time) < engine.AskFresh &&
			!slices.ContainsFunc(e.Promotions, func(p engine.Promotion) bool { return !p.Time.Before(a.Time) }) {
			asks = append(asks, engine.StageAsk{Stage: stage.Name, Ask: a})
		}
	}
	return asks
}

func (d *desk) put(stage string, a engine.Ask) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.asks == nil {
		d.asks = map[string]engine.Ask{}
	}
	d.asks[stage] = a
}
