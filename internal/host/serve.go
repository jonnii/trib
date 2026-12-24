package host

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/jonnii/trib/internal/engine"
	"github.com/jonnii/trib/internal/server"
)

//go:embed web
var web embed.FS

// shortestPassword is the same as for a single project's page.
const shortestPassword = 20

// Serve runs the host and its page until ctx is cancelled.
func (h *Host) Serve(ctx context.Context, addr string) error {
	if h.Password != "" && len(h.Password) < shortestPassword {
		return fmt.Errorf("%s needs at least %d characters", engine.PasswordVariable, shortestPassword)
	}
	name, _, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if h.Password == "" && !engine.Loopback(name) {
		return fmt.Errorf("%q can be reached from other machines, so set %s or use 127.0.0.1", addr, engine.PasswordVariable)
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	// Workers keep requests open for as long as a check takes, so only the start has a limit.
	srv := &http.Server{Handler: h.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 16 << 10}
	stopped := make(chan struct{})
	ctx, stop := context.WithCancel(ctx)
	go func() {
		defer close(stopped)
		h.Run(ctx) // while they stop, workers can still answer
		srv.Close()
	}()
	fmt.Fprintf(h.Out, "looking after its projects at http://%s, %d so far\n", listener.Addr(), len(h.Projects()))
	err = srv.Serve(listener)
	stop()
	<-stopped
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Status is what the page shows about a project.
type Status struct {
	Project
	Problem string `json:"problem,omitempty"` // why it doesn't run
	Work    struct {
		Path     string `json:"path"`
		Password string `json:"password"`
	} `json:"work"` // what a worker needs
}

// Handler answers for the page, for each project's page under /p/, and for their workers.
func (h *Host) Handler() http.Handler {
	files, err := fs.Sub(web, "web")
	if err != nil {
		panic(err) // the files are built in
	}
	mux := http.NewServeMux()
	mux.Handle("/", http.FileServerFS(files))
	mux.Handle("/page/", http.StripPrefix("/page/", http.FileServerFS(server.Files())))
	mux.HandleFunc("GET /projects.json", func(w http.ResponseWriter, _ *http.Request) {
		all := []Status{}
		for _, p := range h.Projects() {
			s := Status{Project: p}
			if r := h.runner(p.Name); r != nil {
				_, _, s.Problem = r.at()
			}
			s.Work.Path, s.Work.Password = "p/"+p.Name, h.WorkPassword(p.Name)
			all = append(all, s)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(all)
	})
	mux.HandleFunc("PUT /projects/{name}", func(w http.ResponseWriter, r *http.Request) {
		var p Project
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&p); err != nil {
			http.Error(w, "that isn't a project", http.StatusBadRequest)
			return
		}
		p.Name = r.PathValue("name")
		if err := h.Put(p); err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, ErrOther) {
				status = http.StatusConflict
			}
			http.Error(w, err.Error(), status)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("DELETE /projects/{name}", func(w http.ResponseWriter, r *http.Request) {
		if err := h.Drop(r.PathValue("name")); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /connect", h.connect)
	mux.HandleFunc("GET /connected", h.connected)
	mux.HandleFunc("GET /connections.json", h.connections)
	mux.HandleFunc("DELETE /connections/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := h.Disconnect(r.PathValue("id")); err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/p/{name}/", h.toPage)
	mux.HandleFunc("GET /p/{name}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/p/"+url.PathEscape(r.PathValue("name"))+"/", http.StatusSeeOther)
	})

	// These have checks of their own: workers have a password for their project, and what the
	// forge sends is signed.
	open := http.NewServeMux()
	open.HandleFunc("/p/{name}/work/", h.toWork)
	open.HandleFunc("POST /p/{name}/hooks/forge", h.toPage)
	open.HandleFunc("POST /hooks/{id}", h.hook)
	open.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, "ok") })
	open.HandleFunc("GET /version", func(w http.ResponseWriter, _ *http.Request) {
		if engine.Version() == "" {
			http.Error(w, "unknown", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(w, engine.Version())
	})
	// The browser adds the password by itself, so another site could send something along.
	sameSite := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if name, _, err := net.SplitHostPort(r.Host); h.Password == "" && !engine.Loopback(r.Host) && (err != nil || !engine.Loopback(name)) {
			// Another site can point its own name at this machine.
			http.Error(w, "unknown host", http.StatusForbidden)
			return
		}
		if _, pattern := open.Handler(r); pattern != "" {
			open.ServeHTTP(w, r)
			return
		}
		if _, given, _ := r.BasicAuth(); h.Password != "" && !same(given, h.Password) {
			w.Header().Set("WWW-Authenticate", `Basic realm="trib", charset="UTF-8"`)
			http.Error(w, "wrong or missing password", http.StatusUnauthorized)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/p/") { // those say it themselves
			head := w.Header()
			head.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
			head.Set("X-Content-Type-Options", "nosniff")
			head.Set("Referrer-Policy", "no-referrer")
			head.Set("Cache-Control", "no-store")
		}
		sameSite.ServeHTTP(w, r)
	})
}

func same(a, b string) bool {
	x, y := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(x[:], y[:]) == 1
}

func (h *Host) runner(name string) *runner {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.running[name]
}

// toPage passes a request on to a project's page, as whoever sent it.
func (h *Host) toPage(w http.ResponseWriter, r *http.Request) {
	run := h.runner(r.PathValue("name"))
	if run == nil {
		http.Error(w, "there is no such project", http.StatusNotFound)
		return
	}
	page, _, problem := run.at()
	who, _, _ := r.BasicAuth()
	h.pass(w, r, page, problem, func(out *http.Request) { out.SetBasicAuth(who, h.within) })
}

// toWork passes on what a worker sends. The project's trib watch looks at its password, but
// nobody without one gets to know which projects there are.
func (h *Host) toWork(w http.ResponseWriter, r *http.Request) {
	run := h.runner(r.PathValue("name"))
	if _, given, _ := r.BasicAuth(); run == nil || !same(given, h.WorkPassword(r.PathValue("name"))) {
		http.Error(w, "wrong password", http.StatusUnauthorized)
		return
	}
	_, work, problem := run.at()
	h.pass(w, r, work, problem, nil)
}

func (h *Host) pass(w http.ResponseWriter, r *http.Request, to, problem string, change func(*http.Request)) {
	if to == "" {
		http.Error(w, "this project isn't running: "+problem, http.StatusServiceUnavailable)
		return
	}
	(&httputil.ReverseProxy{
		FlushInterval: -1, // news and progress come a line at a time
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL.Scheme, p.Out.URL.Host = "http", to
			_, path, _ := strings.Cut(strings.TrimPrefix(p.In.URL.Path, "/p/"), "/")
			p.Out.URL.Path, p.Out.URL.RawPath = "/"+path, ""
			if change != nil {
				change(p.Out)
			}
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil {
				http.Error(w, "this project isn't answering: "+err.Error(), http.StatusBadGateway)
			}
		},
	}).ServeHTTP(w, r)
}
