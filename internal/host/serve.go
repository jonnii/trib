package host

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"github.com/jonnii/trib/internal/engine"
	"github.com/jonnii/trib/internal/httpx"
	"github.com/jonnii/trib/internal/server"
)

//go:embed web
var web embed.FS

// Serve runs the host and its page until ctx is cancelled.
func (h *Host) Serve(ctx context.Context, addr string) error {
	if err := httpx.CheckPassword(h.Password, engine.PasswordVariable); err != nil {
		return err
	}
	listener, err := httpx.Listen(addr, h.Password, engine.PasswordVariable)
	if err != nil {
		return err
	}
	// Workers keep requests open for as long as a check takes, so only the start has a limit.
	srv := &http.Server{Handler: h.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: httpx.IdleTimeout, MaxHeaderBytes: httpx.MaxHeaderBytes}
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
	open.HandleFunc("POST /p/{name}/hooks/forge", h.fromForge)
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
		if h.Password == "" && !httpx.LoopbackHost(r.Host) {
			// Another site can point its own name at this machine.
			http.Error(w, "unknown host", http.StatusForbidden)
			return
		}
		if _, pattern := open.Handler(r); pattern != "" {
			open.ServeHTTP(w, r)
			return
		}
		if _, given, _ := r.BasicAuth(); h.Password != "" && !httpx.SameSecret(given, h.Password) {
			httpx.RequirePassword(w)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/p/") { // those say it themselves
			httpx.PageHeaders(w.Header(), "'self'")
		}
		sameSite.ServeHTTP(w, r)
	})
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

// fromForge passes on what a forge sends to a project's page, which looks at the signature.
// Anyone can send something here, so every refusal is the same: it doesn't tell which
// projects there are, or how they are doing.
func (h *Host) fromForge(w http.ResponseWriter, r *http.Request) {
	refuse := func(w http.ResponseWriter) {
		http.Error(w, "this wasn't accepted, and the page of trib host may say why", http.StatusUnauthorized)
	}
	to := ""
	if run := h.runner(r.PathValue("name")); run != nil {
		to, _, _ = run.at()
	}
	if to == "" {
		refuse(w)
		return
	}
	proxy := h.proxy(to, func(out *http.Request) { out.Header.Del("Authorization") })
	proxy.ModifyResponse = func(res *http.Response) error {
		if res.StatusCode >= http.StatusBadRequest {
			return errors.New(res.Status)
		}
		return nil
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, _ error) { refuse(w) }
	proxy.ServeHTTP(w, r)
}

// toWork passes on what a worker sends. The project's trib watch looks at its password, but
// nobody without one gets to know which projects there are.
func (h *Host) toWork(w http.ResponseWriter, r *http.Request) {
	run := h.runner(r.PathValue("name"))
	if _, given, _ := r.BasicAuth(); run == nil || !httpx.SameSecret(given, h.WorkPassword(r.PathValue("name"))) {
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
	proxy := h.proxy(to, change)
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		if r.Context().Err() == nil {
			http.Error(w, "this project isn't answering: "+err.Error(), http.StatusBadGateway)
		}
	}
	proxy.ServeHTTP(w, r)
}

// proxy passes requests on to one of a project's programs, without the /p/<name> in front.
func (h *Host) proxy(to string, change func(*http.Request)) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		FlushInterval: -1, // news and progress come a line at a time
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL.Scheme, p.Out.URL.Host = "http", to
			_, path, _ := strings.Cut(strings.TrimPrefix(p.In.URL.Path, "/p/"), "/")
			p.Out.URL.Path, p.Out.URL.RawPath = "/"+path, ""
			if change != nil {
				change(p.Out)
			}
		},
	}
}
