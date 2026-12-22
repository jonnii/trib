package main

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"sync"
	"time"
)

//go:embed web
var web embed.FS

// refreshEvery limits how often viewers can make trib ask the remote for news.
const refreshEvery = 3 * time.Second

// Serve shows a branch on a web page until ctx is cancelled. It only reads. There
// is no login yet, so it only listens to this machine.
func (t *Trib) Serve(ctx context.Context, branch, addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if !loopback(host) {
		return fmt.Errorf("%q can be reached from other machines, and trib has no login yet; use 127.0.0.1", addr)
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: t.handler(ctx, branch), ReadHeaderTimeout: 5 * time.Second}
	defer context.AfterFunc(ctx, func() { srv.Close() })()
	fmt.Fprintf(t.out, "showing %s at http://%s\n", branch, listener.Addr())
	if err := srv.Serve(listener); ctx.Err() == nil {
		return err
	}
	return nil
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

func (t *Trib) handler(ctx context.Context, branch string) http.Handler {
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
		}
	)
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(files))
	mux.HandleFunc("GET /status.json", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if time.Since(last) >= refreshEvery {
			// Not the request's context, because others may be waiting for this too.
			if s, err := t.Snapshot(ctx, branch); err != nil {
				reply.Problem = err.Error()
			} else {
				reply.Snapshot, reply.Problem = s, ""
			}
			last = time.Now()
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(reply)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Another site can point its own name at this machine to read the page
		// through a visitor's browser, but the browser still says which name it used.
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if !loopback(host) {
			http.Error(w, "unknown host", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}
