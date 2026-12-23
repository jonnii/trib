package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"time"
)

//go:embed web
var web embed.FS

// passwordVariable is the environment variable holding the page's password. It isn't
// a flag, because every user of a machine can see its processes' flags.
const passwordVariable = "TRIB_PASSWORD"

// refreshEvery limits how often viewers can make trib ask the remote for news.
const refreshEvery = 3 * time.Second

// healthEvery is the same for people without the password.
const healthEvery = 30 * time.Second

// versionVariable is the environment variable holding the commit this trib was
// built from, for builds that can't see the repository.
const versionVariable = "TRIB_VERSION"

func version() string {
	if v := os.Getenv(versionVariable); v != "" {
		return v
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" {
				return s.Value
			}
		}
	}
	return ""
}

// shortestPassword rules out ones that could be guessed, since nothing limits how
// often someone can try.
const shortestPassword = 20

// Serve shows a branch on a web page until ctx is cancelled. It only reads, and
// keeps what people decide there for the trib watch that asks for it.
// Without a password, it only listens to this machine.
func (t *Trib) Serve(ctx context.Context, branch, addr, password string) error {
	if password != "" && len(password) < shortestPassword {
		return fmt.Errorf("%s needs at least %d characters", passwordVariable, shortestPassword)
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if password == "" && !loopback(host) {
		return fmt.Errorf("%q can be reached from other machines, so set %s or use 127.0.0.1", addr, passwordVariable)
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:        t.handler(ctx, branch, password),
		ReadTimeout:    5 * time.Second,
		IdleTimeout:    2 * time.Minute,
		MaxHeaderBytes: 16 << 10,
	}
	defer context.AfterFunc(ctx, func() { srv.Close() })()
	fmt.Fprintf(t.out, "showing %s at http://%s\n", branch, listener.Addr())
	if err := srv.Serve(listener); ctx.Err() == nil {
		return err
	}
	return nil
}

// same compares secrets without the time it takes giving away how close they are.
func same(a, b string) bool {
	x, y := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(x[:], y[:]) == 1
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

func (t *Trib) handler(ctx context.Context, branch, password string) http.Handler {
	files, err := fs.Sub(web, "web")
	if err != nil {
		panic(err) // the files are built in
	}
	var (
		mu    sync.Mutex
		last  time.Time
		reply struct {
			*Snapshot
			Problem string `json:"problem,omitempty"` // why the snapshot is old or missing
			// Promotes says that somebody can promote from the page, because trib watch
			// asks it. Asked is what they did that trib watch hasn't said anything about.
			Promotes bool       `json:"promotes,omitempty"`
			Asked    []StageAsk `json:"asked,omitempty"`
		}
		decided desk
	)
	// refresh needs mu.
	refresh := func(oldest time.Duration) {
		if time.Since(last) >= oldest {
			// Not the request's context, because others may be waiting for this too.
			if s, err := t.Snapshot(ctx, branch); err != nil {
				reply.Problem = err.Error()
			} else {
				reply.Snapshot, reply.Problem = s, ""
			}
			last = time.Now()
		}
	}
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(files))
	mux.HandleFunc("GET /status.json", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		refresh(refreshEvery)
		reply.Promotes, reply.Asked = decided.open(), decided.waiting(reply.Snapshot)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(reply)
	})
	mux.HandleFunc("GET /manifest.json", func(w http.ResponseWriter, r *http.Request) {
		m, err := t.Manifest(t.here(branch), r.FormValue("stage"), r.FormValue("commit"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(m)
	})
	mux.HandleFunc("GET /diff.txt", func(w http.ResponseWriter, r *http.Request) {
		diff, err := t.diff(r.Context(), t.here(branch), r.FormValue("from"), r.FormValue("to"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprint(w, diff)
	})
	mux.HandleFunc("GET "+askedPath, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(decided.take())
	})
	// The browser adds the password by itself, so another site could send this along.
	sameSite := http.NewCrossOriginProtection()
	mux.Handle("POST /promote", sameSite.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var a StageAsk
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&a); err != nil {
			http.Error(w, "that isn't a promotion", http.StatusBadRequest)
			return
		}
		if !decided.open() {
			http.Error(w, "trib watch isn't asking this page what to promote", http.StatusConflict)
			return
		}
		m, err := t.Manifest(t.here(branch), a.Stage, a.Commit)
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
		who, _, _ := r.BasicAuth()
		if who = strings.Join(strings.Fields(who), " "); who == "" {
			who = "somebody"
		}
		if len(who) > 60 {
			who = who[:60]
		}
		decided.put(a.Stage, Ask{Commit: a.Commit, From: a.From, By: strings.ToValidUTF8(who, "") + " on the page", Time: time.Now().UTC()})
		w.WriteHeader(http.StatusAccepted)
	})))
	// These answer without a password, so that a stage's checks need no secrets.
	// They say nothing about what is in the repository.
	open := http.NewServeMux()
	open.HandleFunc("GET /version", func(w http.ResponseWriter, _ *http.Request) {
		v := version()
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
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, pattern := open.Handler(r); pattern != "" && password != "" {
			w.Header().Set("Cache-Control", "no-store")
			open.ServeHTTP(w, r)
			return
		}
		if password != "" {
			if _, given, _ := r.BasicAuth(); !same(given, password) {
				w.Header().Set("WWW-Authenticate", `Basic realm="trib", charset="UTF-8"`)
				http.Error(w, "wrong or missing password", http.StatusUnauthorized)
				return
			}
		} else if host, _, err := net.SplitHostPort(r.Host); !loopback(r.Host) && (err != nil || !loopback(host)) {
			// Another site can point its own name at this machine to read the page
			// through a visitor's browser, but the browser still says which name it used.
			http.Error(w, "unknown host", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		if _, pattern := open.Handler(r); pattern != "" {
			open.ServeHTTP(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
