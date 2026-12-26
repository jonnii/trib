package server

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/internal/engine"
	"github.com/jonnii/trib/internal/httpx"
)

const (
	// signedInFor is how long someone stays signed in, and signInWithin how long they have to
	// come back from the tool.
	signedInFor  = 12 * time.Hour
	signInWithin = 10 * time.Minute
	// accessFor is how long an answer about what somebody can do counts. If there is no new one,
	// they can go on looking for lookFor, but not promote. trib then asks again after askAgain.
	accessFor = 5 * time.Minute
	lookFor   = time.Hour
	askAgain  = 30 * time.Second
	// signInsAtOnce is how many sign-ins the adapter works on at the same time. Anyone can
	// start one.
	signInsAtOnce = 4

	sessionCookie = "trib-session"
	startCookie   = "trib-sign-in"
)

// people lets those who have access to the repository use the page, with their own account at
// the team's tool. Nothing here is kept on disk: who somebody is stays in their browser, signed.
type people struct {
	ask    func(ctx context.Context, question any, answer adapter.Answer) error
	remote string
	secret []byte
	tool   string // its name, for people
	now    func() time.Time
	slots  chan struct{}

	mu    sync.Mutex
	known map[person]*access
}

// person is an account at the tool.
type person struct{ ID, Name string }

// access is what trib knows about what somebody can do.
type access struct {
	mu      sync.Mutex // held while the adapter is asked
	can     may
	at      time.Time // when the tool said so, or zero
	tried   time.Time // when it couldn't be asked
	problem error     // why not
}

// may is what somebody can do on the page.
type may int

const (
	mayNothing may = iota
	mayLook
	mayPromote
)

// mayDo decides that. Anyone can read a public repository, so that is no reason to show them
// the page. Whoever can push can promote with trib promote anyway.
func mayDo(a adapter.PersonAnswer) may {
	switch {
	case a.Can == adapter.CanPush:
		return mayPromote
	case a.Can == adapter.CanRead && !*a.Public:
		return mayLook
	}
	return mayNothing
}

func newPeople(ctx context.Context, remote string, secret []byte, ask func(context.Context, any, adapter.Answer) error) (*people, error) {
	p := &people{ask: ask, remote: remote, secret: secret, now: time.Now, slots: make(chan struct{}, signInsAtOnce), known: map[person]*access{}}
	// Better not to start than to find out when somebody signs in.
	var a adapter.SignInAnswer
	err := ask(ctx, adapter.SignInRequest{Version: adapter.Version, Ask: "sign-in", Back: "https://trib.invalid/signed-in", State: "state", Challenge: challenge("")}, &a)
	p.tool = a.Tool
	return p, err
}

// may says what somebody can do. now asks the tool for it, whatever it said a moment ago.
func (p *people) may(ctx context.Context, who person, now bool) (may, error) {
	p.mu.Lock()
	a := p.known[who]
	if a == nil {
		for other, old := range p.known { // forget those who left
			if old.mu.TryLock() {
				if p.now().Sub(old.at) > signedInFor && p.now().Sub(old.tried) > signedInFor {
					delete(p.known, other)
				}
				old.mu.Unlock()
			}
		}
		a = &access{}
		p.known[who] = a
	}
	p.mu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	if !now && p.now().Sub(a.at) < accessFor {
		return a.can, nil
	}
	if now || p.now().Sub(a.tried) >= askAgain {
		var answer adapter.PersonAnswer
		// Others may be waiting for this too, so it goes on if this one leaves.
		err := p.ask(context.WithoutCancel(ctx), adapter.PersonRequest{Version: adapter.Version, Ask: "person", Remote: p.remote, ID: who.ID, Name: who.Name}, &answer)
		if err == nil {
			a.can, a.at, a.tried, a.problem = mayDo(answer), p.now(), time.Time{}, nil
			return a.can, nil
		}
		a.tried, a.problem = p.now(), err
		log.Printf("can't ask %s what %s can do: %v", p.tool, who.Name, err)
	}
	if !now && p.now().Sub(a.at) < lookFor {
		return min(a.can, mayLook), nil
	}
	return mayNothing, a.problem
}

// sealed is what a browser keeps. Kind keeps one cookie from being taken for another.
type sealed struct {
	Kind string    `json:"kind"`
	Ends time.Time `json:"ends"`
	Who  person    `json:"who,omitzero"`
	// These are for someone who is on the way to the tool.
	State    string `json:"state,omitempty"`
	Verifier string `json:"verifier,omitempty"`
	View     string `json:"view,omitempty"` // what they wanted to look at, as an address within the page
}

func (p *people) sign(data string) string {
	mac := hmac.New(sha256.New, p.secret)
	mac.Write([]byte(data))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (p *people) put(w http.ResponseWriter, r *http.Request, s sealed) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	text := base64.RawURLEncoding.EncodeToString(data)
	http.SetCookie(w, cookie(r, s.Kind, text+"."+p.sign(text), int(s.Ends.Sub(p.now()).Seconds())))
	return nil
}

func (p *people) get(r *http.Request, kind string) (s sealed, ok bool) {
	c, err := r.Cookie(cookieName(r, kind))
	if err != nil {
		return s, false
	}
	text, signature, _ := strings.Cut(c.Value, ".")
	if !hmac.Equal([]byte(signature), []byte(p.sign(text))) {
		return s, false
	}
	data, err := base64.RawURLEncoding.DecodeString(text)
	if err != nil || json.Unmarshal(data, &s) != nil {
		return sealed{}, false
	}
	return s, s.Kind == kind && p.now().Before(s.Ends)
}

// cookieName has a prefix that keeps other sites under the same domain from setting it. See
// https://developer.mozilla.org/docs/Web/HTTP/Reference/Headers/Set-Cookie#cookie_prefixes.
func cookieName(r *http.Request, kind string) string {
	if httpx.Secure(r) {
		return "__Host-" + kind
	}
	return kind
}

func cookie(r *http.Request, kind, value string, seconds int) *http.Cookie {
	return &http.Cookie{Name: cookieName(r, kind), Value: value, Path: "/", MaxAge: seconds,
		Secure: httpx.Secure(r), HttpOnly: true, SameSite: http.SameSiteLaxMode}
}

func challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// add adds the pages for signing in and out.
func (p *people) add(mux *http.ServeMux, password string) {
	mux.HandleFunc("GET /sign-in", p.limited(p.start))
	mux.HandleFunc("GET /signed-in", p.limited(p.back))
	mux.HandleFunc("GET /with-password", func(w http.ResponseWriter, r *http.Request) {
		if _, given, _ := r.BasicAuth(); !httpx.SameSecret(given, password) {
			httpx.RequirePassword(w)
			return
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
	sameSite := http.NewCrossOriginProtection()
	mux.Handle("POST /sign-out", sameSite.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, cookie(r, sessionCookie, "", -1))
		w.WriteHeader(http.StatusNoContent)
	})))
	// The page for signing in needs these.
	for _, name := range []string{"/page.css", "/favicon.svg", "/icon.png"} {
		mux.Handle("GET "+name, http.FileServerFS(Files()))
	}
}

func (p *people) limited(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		select {
		case p.slots <- struct{}{}:
			defer func() { <-p.slots }()
			h(w, r)
		default:
			p.page(w, http.StatusServiceUnavailable, "", "Too many people are signing in right now. Try again in a moment.")
		}
	}
}

// start sends someone to the tool.
func (p *people) start(w http.ResponseWriter, r *http.Request) {
	s := sealed{Kind: startCookie, Ends: p.now().Add(signInWithin), State: rand.Text(), Verifier: rand.Text() + rand.Text(), View: viewOf(r.URL.Query().Get("to"))}
	if len(s.View) > 1000 { // a browser wouldn't keep it
		s.View = ""
	}
	var a adapter.SignInAnswer
	err := p.ask(r.Context(), adapter.SignInRequest{Version: adapter.Version, Ask: "sign-in", Back: httpx.Home(r) + "/signed-in", State: s.State, Challenge: challenge(s.Verifier)}, &a)
	if err == nil {
		err = p.put(w, r, s)
	}
	if err != nil {
		log.Printf("can't send someone to %s: %v", p.tool, err)
		p.page(w, http.StatusBadGateway, "", "That didn’t work. The log of trib serve says why.")
		return
	}
	http.Redirect(w, r, a.URL, http.StatusSeeOther)
}

// back is where the tool sends them afterwards.
func (p *people) back(w http.ResponseWriter, r *http.Request) {
	s, ok := p.get(r, startCookie)
	http.SetCookie(w, cookie(r, startCookie, "", -1))
	query := map[string]string{}
	for name, values := range r.URL.Query() {
		query[name] = values[0]
	}
	if !ok || !hmac.Equal([]byte(query["state"]), []byte(s.State)) {
		p.page(w, http.StatusBadRequest, "", "That took too long, or began in another browser. Try again.")
		return
	}
	var a adapter.SignedInAnswer
	if err := p.ask(r.Context(), adapter.SignedInRequest{Version: adapter.Version, Ask: "signed-in", Query: query, Back: httpx.Home(r) + "/signed-in", Verifier: s.Verifier}, &a); err != nil {
		log.Printf("couldn't sign someone in with %s: %v", p.tool, err)
		p.page(w, http.StatusBadGateway, s.View, "You’re not signed in: "+err.Error())
		return
	}
	who := person{a.ID, a.Name}
	switch can, err := p.may(r.Context(), who, true); {
	case err != nil:
		p.page(w, http.StatusBadGateway, s.View, fmt.Sprintf("%s didn’t say what %s can do here. The log of trib serve says why.", p.tool, who.Name))
	case can == mayNothing:
		p.page(w, http.StatusForbidden, s.View, noAccess(who))
	default:
		if err := p.put(w, r, sealed{Kind: sessionCookie, Ends: p.now().Add(signedInFor), Who: who}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		http.Redirect(w, r, cmp.Or(s.View, "/"), http.StatusSeeOther)
	}
}

func noAccess(who person) string {
	return who.Name + " can’t open this page. It is for people who can push to the repository, or read it if it is private."
}

var signInPage = template.Must(template.New("").Parse(`<!DOCTYPE html>
<html lang="en">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width">
<title>Sign in · trib</title>
<link rel="icon" href="/favicon.svg" type="image/svg+xml">
<link rel="stylesheet" href="/page.css">
<main id="sign-in">
  <img src="/favicon.svg" alt="" width="40" height="40">
  <h1>Sign in to trib</h1>
  {{with .Problem}}<p class="why" role="alert">{{.}}</p>{{end}}
  <a class="go" href="/sign-in{{with .View}}?to={{.}}{{end}}">Sign in with {{.Tool}}</a>
  <a class="detail" href="/with-password">Use the password instead</a>
</main>
</html>
`))

// page asks someone to sign in.
func (p *people) page(w http.ResponseWriter, status int, view, problem string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	signInPage.Execute(w, struct{ Tool, Problem, View string }{p.tool, problem, view})
}

// visitor is whoever sent a request.
type visitor struct {
	name     string // what they are called, or say they are
	can      may
	verified bool // the tool says who they are
}

type visitorKey struct{}

func visitorOf(r *http.Request) visitor {
	v, _ := r.Context().Value(visitorKey{}).(visitor)
	return v
}

// forTribWatch says whether only trib watch, which has the password, may do something. Asking
// for what people decided makes the page think that somebody will do it. All that people can
// change here is what runs in an environment, and which tests are muted.
func forTribWatch(r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return r.URL.Path == engine.AskedPath || r.URL.Path == engine.AskedMutesPath || r.URL.Path == engine.WatchPath
	}
	return r.URL.Path != "/promote" && r.URL.Path != mutePath
}

// let passes a request on to next if whoever sent it may do that.
func (p *people) let(w http.ResponseWriter, r *http.Request, password string, next http.Handler) {
	refused := ""
	if s, ok := p.get(r, sessionCookie); ok && !forTribWatch(r) {
		promoting := r.Method != http.MethodGet && r.Method != http.MethodHead
		switch can, err := p.may(r.Context(), s.Who, promoting); {
		case err != nil && promoting:
			http.Error(w, fmt.Sprintf("%s doesn't say what %s can do right now, so try again in a moment", p.tool, s.Who.Name), http.StatusServiceUnavailable)
			return
		case err != nil:
			refused = fmt.Sprintf("%s doesn’t say what %s can do here right now.", p.tool, s.Who.Name)
		case can == mayNothing:
			refused = noAccess(s.Who)
		case promoting && can < mayPromote:
			http.Error(w, s.Who.Name+" can look at this, but only people who can push to the repository can change anything", http.StatusForbidden)
			return
		default:
			ctx, stop := context.WithDeadline(context.WithValue(r.Context(), visitorKey{}, visitor{s.Who.Name, can, true}), s.Ends)
			defer stop()
			go p.watch(ctx, stop, s.Who)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
	}
	if name, given, _ := r.BasicAuth(); httpx.SameSecret(given, password) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), visitorKey{}, visitor{name: name, can: mayPromote})))
		return
	}
	if r.Method == http.MethodGet && isView(r.URL.Path) {
		view := viewOf(r.URL.RequestURI())
		if view == "/" {
			view = ""
		}
		p.page(w, http.StatusUnauthorized, view, refused)
		return
	}
	http.Error(w, "sign in first", http.StatusUnauthorized)
}

// watch ends what someone is looking at once they may not any more. News goes on for as long
// as the page is open.
func (p *people) watch(ctx context.Context, stop func(), who person) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(accessFor):
		}
		if can, err := p.may(ctx, who, false); err != nil || can == mayNothing {
			stop()
			return
		}
	}
}

// openPeople gets the adapter that people sign in with ready.
func openPeople(ctx context.Context, t *engine.Trib, name, password string, hosted bool) (*people, error) {
	switch {
	case hosted:
		return nil, errors.New("-people doesn't work for the pages of trib host yet")
	case password == "":
		return nil, fmt.Errorf("-people needs %s too, which trib watch uses", engine.PasswordVariable)
	}
	p, err := newPeople(ctx, "origin", engine.PeopleSecret(password), func(ctx context.Context, question any, answer adapter.Answer) error {
		return t.AskPeople(ctx, name, question, answer)
	})
	if err != nil {
		return nil, fmt.Errorf("-people %s: %w", name, err)
	}
	return p, nil
}
