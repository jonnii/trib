package server

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"runtime/debug"
	"sync"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

//go:embed web
var web embed.FS

// PasswordVariable is the environment variable holding the page's password. It isn't
// a flag, because every user of a machine can see its processes' flags.
const PasswordVariable = "TRIB_PASSWORD"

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

// Serve shows a branch on a web page until ctx is cancelled. It only reads.
// Without a password, it only listens to this machine.
func Serve(ctx context.Context, t *engine.Trib, out io.Writer, branch, addr, password string) error {
	if password != "" && len(password) < shortestPassword {
		return fmt.Errorf("%s needs at least %d characters", PasswordVariable, shortestPassword)
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if password == "" && !loopback(host) {
		return fmt.Errorf("%q can be reached from other machines, so set %s or use 127.0.0.1", addr, PasswordVariable)
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:        Handler(ctx, t, branch, password),
		ReadTimeout:    5 * time.Second,
		IdleTimeout:    2 * time.Minute,
		MaxHeaderBytes: 16 << 10,
	}
	defer context.AfterFunc(ctx, func() { srv.Close() })()
	fmt.Fprintf(out, "showing %s at http://%s\n", branch, listener.Addr())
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

func Handler(ctx context.Context, t *engine.Trib, branch, password string) http.Handler {
	files, err := fs.Sub(web, "web")
	if err != nil {
		panic(err) // the files are built in
	}
	var (
		mu    sync.Mutex
		last  time.Time
		reply struct {
			*engine.Snapshot
			Problem string `json:"problem,omitempty"` // why the snapshot is old or missing
		}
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
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(reply)
	})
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
