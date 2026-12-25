package engine

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"strings"
	"time"
)

// WorkPasswordVariable is the environment variable holding what workers and trib watch
// know each other by. Checks don't get to see it.
const WorkPasswordVariable = "TRIB_WORK_PASSWORD"

const (
	// NextPath is where a worker asks for a job, and waits until there is one.
	NextPath = "/work/next"
	// JobPath and a job's id is where a worker says how it goes, for as long as it takes.
	JobPath = "/work/job/"
	// GitPath is where a worker fetches commits, with git.
	GitPath = "/work/git"
)

// Workers has checks run on workers that connect to addr, instead of on this machine.
func (t *Trib) Workers(addr, password string) error {
	if len(password) < shortestWorkPassword {
		return fmt.Errorf("%s needs at least %d characters", WorkPasswordVariable, shortestWorkPassword)
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	pool := newPool(t.repo, password, t.out)
	t.backend = pool
	fmt.Fprintf(t.out, "waiting for workers on %s\n", listener.Addr())
	go func() {
		server := &http.Server{Handler: pool, ReadHeaderTimeout: 10 * time.Second}
		fmt.Fprintf(t.out, "can't hear workers any more: %v\n", server.Serve(listener))
	}()
	return nil
}

const shortestWorkPassword = 20

func (p *Pool) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	_, password, _ := r.BasicAuth()
	if subtle.ConstantTimeCompare([]byte(password), []byte(p.password)) != 1 {
		http.Error(w, "wrong password", http.StatusUnauthorized)
		return
	}
	id, isJob := strings.CutPrefix(r.URL.Path, JobPath)
	switch {
	case strings.HasPrefix(r.URL.Path, GitPath+"/"):
		p.serve(w, r)
	case r.Method != http.MethodPost:
		http.Error(w, "only POST", http.StatusMethodNotAllowed)
	case r.URL.Path == NextPath:
		p.next(w, r)
	case strings.HasPrefix(r.URL.Path, AnswerPath):
		p.answer(w, r, attemptID(strings.TrimPrefix(r.URL.Path, AnswerPath)))
	case isJob:
		p.follow(w, r, attemptID(id))
	default:
		http.NotFound(w, r)
	}
}

// next answers a worker that asks for a job.
func (p *Pool) next(w http.ResponseWriter, r *http.Request) {
	var offer Offer
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&offer); err != nil || offer.Name == "" || offer.Most < 1 {
		http.Error(w, "that isn't an offer to work", http.StatusBadRequest)
		return
	}
	sent, ok := p.assignment(r.Context(), offer)
	if !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(sent) // if this fails, the job is missed soon
}

// follow hears how a job goes. The answer only comes at the end, or as soon as nobody wants
// to know any more.
func (p *Pool) follow(w http.ResponseWriter, r *http.Request, id attemptID) {
	attempt, stop := p.beginReport(id)
	if stop == nil {
		http.Error(w, "nobody waits for that", http.StatusGone)
		return
	}
	defer stop()
	control := http.NewResponseController(w)
	defer context.AfterFunc(attempt, func() { control.SetReadDeadline(time.Now()) })()
	lines := json.NewDecoder(r.Body)
	for {
		control.SetReadDeadline(time.Now().Add(p.quiet))
		if attempt.Err() != nil {
			http.Error(w, "nobody waits for that any more", http.StatusGone)
			return
		}
		var news JobNews
		if err := lines.Decode(&news); err != nil {
			why := "it hung up"
			if slow, ok := errors.AsType[net.Error](err); ok && slow.Timeout() {
				why = "it went quiet"
			}
			p.lose(id, true, why)
			http.Error(w, "nobody waits for that any more", http.StatusGone)
			return
		}
		if p.report(id, news) {
			return
		}
	}
}

// serve lets a worker fetch from this repository. It can't push.
func (p *Pool) serve(w http.ResponseWriter, r *http.Request) {
	const service = "git-upload-pack"
	args := []string{"-c", "uploadpack.allowAnySHA1InWant=true", "upload-pack", "--stateless-rpc"}
	body := io.Reader(r.Body)
	switch {
	case r.Method == http.MethodGet && r.URL.Path == GitPath+"/info/refs" && r.URL.Query().Get("service") == service:
		args = append(args, "--http-backend-info-refs")
	case r.Method == http.MethodPost && r.URL.Path == GitPath+"/"+service:
		if r.Header.Get("Content-Encoding") == "gzip" {
			unzipped, err := gzip.NewReader(body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			body = unzipped
		}
	default:
		http.Error(w, "workers can only fetch", http.StatusForbidden)
		return
	}
	cmd := exec.CommandContext(r.Context(), "git", append(args, ".")...)
	cmd.Dir, cmd.Env, cmd.WaitDelay = p.repo.Dir, cleanEnv(), time.Second
	version := r.Header.Get("Git-Protocol")
	if version == "version=1" || version == "version=2" {
		cmd.Env = append(cmd.Env, "GIT_PROTOCOL="+version)
	}
	var said bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = body, w, &said
	w.Header().Set("Cache-Control", "no-cache")
	if r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "application/x-"+service+"-advertisement")
		if version != "version=2" {
			fmt.Fprintf(w, "%04x# service=%s\n0000", len("0000# service=\n")+len(service), service)
		}
	} else {
		w.Header().Set("Content-Type", "application/x-"+service+"-result")
	}
	if err := cmd.Run(); err != nil && r.Context().Err() == nil {
		fmt.Fprintf(p.out, "a worker couldn't fetch: %v\n%s", err, &said)
	}
}
