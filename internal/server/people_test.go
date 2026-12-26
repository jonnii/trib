package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/internal/engine"
)

const peoplePassword = "a long enough password"

// tool is a made-up one that people have accounts at.
type tool struct {
	t         *testing.T
	can       string
	public    bool
	down      bool
	asked     int
	challenge string
}

func (f *tool) ask(_ context.Context, question any, answer adapter.Answer) error {
	switch q := question.(type) {
	case adapter.SignInRequest:
		f.challenge = q.Challenge
		*answer.(*adapter.SignInAnswer) = adapter.SignInAnswer{Tool: "Forge", URL: "https://forge.example/?" + url.Values{"back": {q.Back}, "state": {q.State}}.Encode()}
	case adapter.SignedInRequest:
		if q.Query["code"] != "right" || challenge(q.Verifier) != f.challenge {
			return errors.New("wrong code")
		}
		*answer.(*adapter.SignedInAnswer) = adapter.SignedInAnswer{ID: "7", Name: "ann"}
	case adapter.PersonRequest:
		f.asked++
		if q.ID != "7" || q.Name != "ann" || q.Remote != "origin" {
			f.t.Errorf("asked about %+v", q)
		}
		if f.down {
			return errors.New("no route to it")
		}
		public := f.public
		*answer.(*adapter.PersonAnswer) = adapter.PersonAnswer{Can: f.can, Public: &public}
	}
	return nil
}

// browser keeps cookies.
type browser struct {
	h       http.Handler
	cookies map[string]string
}

func (b *browser) do(method, path string, change ...func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	r.Host = "trib.example.com"
	r.Header.Set("X-Forwarded-Proto", "https")
	for name, value := range b.cookies {
		r.AddCookie(&http.Cookie{Name: name, Value: value})
	}
	for _, c := range change {
		c(r)
	}
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || !strings.HasPrefix(c.Name, "__Host-") {
			panic("a cookie that others can get at: " + c.String())
		}
		b.cookies[c.Name] = c.Value
		if c.MaxAge < 0 {
			delete(b.cookies, c.Name)
		}
	}
	return w
}

// signIn goes to the tool and comes back.
func (b *browser) signIn(t *testing.T, view, code string) *httptest.ResponseRecorder {
	t.Helper()
	w := b.do("GET", "/sign-in"+view)
	to, err := url.Parse(w.Header().Get("Location"))
	if err != nil || w.Code != http.StatusSeeOther || to.Host != "forge.example" || to.Query().Get("back") != "https://trib.example.com/signed-in" {
		t.Fatalf("sent to %d %s, %v", w.Code, to, err)
	}
	return b.do("GET", "/signed-in?"+url.Values{"code": {code}, "state": {to.Query().Get("state")}}.Encode())
}

func withPassword(r *http.Request) { r.SetBasicAuth("bob", peoplePassword) }

// signingIn has a page that people sign in to. What gets through is answered with who it was.
func signingIn(t *testing.T) (*tool, *people, *browser) {
	f := &tool{t: t, can: adapter.CanPush, public: true}
	p, err := newPeople(context.Background(), "origin", []byte("a secret"), f.ask)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	p.add(mux, peoplePassword)
	page := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v := visitorOf(r)
		io.WriteString(w, v.name)
		if v.verified {
			io.WriteString(w, " verified")
		}
	})
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, pattern := mux.Handler(r); pattern != "" {
			mux.ServeHTTP(w, r)
			return
		}
		p.let(w, r, peoplePassword, page)
	})
	return f, p, &browser{h, map[string]string{}}
}

func TestSigningIn(t *testing.T) {
	_, p, b := signingIn(t)
	if w := b.do("GET", "/promote/a?me=ann"); w.Code != 401 || w.Header().Get("WWW-Authenticate") != "" || !strings.Contains(w.Body.String(), `href="/sign-in?to=%2fpromote%2fa%3fme%3dann"`) || !strings.Contains(w.Body.String(), "Sign in with Forge") {
		t.Errorf("a stranger got %d %s", w.Code, w.Body)
	}
	if w := b.do("GET", "/status.json"); w.Code != 401 || w.Body.String() != "sign in first\n" {
		t.Errorf("a stranger got %d %s", w.Code, w.Body)
	}
	if w := b.signIn(t, "?to=/promote/a%3Fme=ann", "right"); w.Code != 303 || w.Header().Get("Location") != "/promote/a?me=ann" {
		t.Fatalf("got %d %s %s", w.Code, w.Header(), w.Body)
	}
	if w := b.do("GET", "/status.json"); w.Code != 200 || w.Body.String() != "ann verified" {
		t.Errorf("got %d %s", w.Code, w.Body)
	}

	// Nobody can change who they are, or use what is for something else.
	name := "__Host-" + sessionCookie
	good := b.cookies[name]
	for _, bad := range []string{good + "x", "x" + good, "." + p.sign(""), strings.Split(good, ".")[0], ""} {
		b.cookies[name] = bad
		if w := b.do("GET", "/status.json"); w.Code != 401 {
			t.Errorf("got in with the cookie %q", bad)
		}
	}
	delete(b.cookies, name)
	b.do("GET", "/sign-in")
	b.cookies[name] = b.cookies["__Host-"+startCookie]
	if w := b.do("GET", "/status.json"); w.Code != 401 {
		t.Error("got in by starting to sign in")
	}

	b.cookies[name] = good
	crossSite := func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }
	if w := b.do("POST", "/sign-out", crossSite); w.Code != 403 || b.cookies[name] == "" {
		t.Errorf("another site signed someone out: %d", w.Code)
	}
	if w := b.do("POST", "/sign-out"); w.Code != 204 || b.cookies[name] != "" {
		t.Errorf("not signed out: %d", w.Code)
	}

	b.cookies[name] = good
	now := time.Now().Add(signedInFor + time.Minute)
	p.now = func() time.Time { return now }
	if w := b.do("GET", "/status.json"); w.Code != 401 {
		t.Error("someone stays signed in for good")
	}
}

func TestSigningInThatDoesNotWork(t *testing.T) {
	f, _, b := signingIn(t)
	signedIn := func() bool { return b.cookies["__Host-"+sessionCookie] != "" }
	if w := b.signIn(t, "", "wrong"); w.Code != 502 || signedIn() {
		t.Errorf("a wrong code: %d", w.Code)
	}
	// Otherwise someone could have a person sign in as them, without noticing.
	if w := b.do("GET", "/signed-in?code=right&state="); w.Code != 400 || signedIn() {
		t.Errorf("came from nowhere: %d", w.Code)
	}
	b.do("GET", "/sign-in")
	if w := b.do("GET", "/signed-in?code=right&state=other"); w.Code != 400 || signedIn() {
		t.Errorf("another state: %d", w.Code)
	}
	f.can = adapter.CanRead
	if w := b.signIn(t, "", "right"); w.Code != 403 || signedIn() || !strings.Contains(w.Body.String(), "ann can’t open this page") {
		t.Errorf("anyone can read a public repository: %d %s", w.Code, w.Body)
	}
	f.down = true
	if w := b.signIn(t, "", "right"); w.Code != 502 || signedIn() {
		t.Errorf("nobody knows what they can do: %d", w.Code)
	}
}

func TestWhatPeopleCanDo(t *testing.T) {
	yes, no := true, false
	for _, tt := range []struct {
		can    string
		public *bool
		want   may
	}{
		{adapter.CanPush, &yes, mayPromote}, {adapter.CanPush, &no, mayPromote},
		{adapter.CanRead, &yes, mayNothing}, {adapter.CanRead, &no, mayLook},
		{adapter.CanNothing, &yes, mayNothing}, {adapter.CanNothing, &no, mayNothing},
	} {
		if got := mayDo(adapter.PersonAnswer{Can: tt.can, Public: tt.public}); got != tt.want {
			t.Errorf("%s, public %v: %v", tt.can, *tt.public, got)
		}
	}
}

func TestLosingAccess(t *testing.T) {
	f, p, b := signingIn(t)
	now := time.Now()
	p.now = func() time.Time { return now }
	b.signIn(t, "", "right")
	get := func(method string) int { return b.do(method, "/promote").Code }
	want := func(what string, look, promote int) {
		t.Helper()
		if l, p := get("GET"), get("POST"); l != look || p != promote {
			t.Errorf("%s: looking gives %d and promoting %d, want %d and %d", what, l, p, look, promote)
		}
	}
	want("can push", 200, 200)
	before := f.asked
	for range 5 {
		get("GET")
	}
	if f.asked != before {
		t.Error("each request asks the tool")
	}

	f.public, f.can = false, adapter.CanRead
	want("may only read, which trib finds out when they promote", 200, 403)
	want("may only read", 200, 403)
	if w := b.do("POST", "/mute"); w.Code != 403 {
		t.Errorf("muting without the right to push gives %d", w.Code)
	}
	if w := b.do("GET", "/asked-mutes.json"); w.Code != 401 {
		t.Errorf("asking what trib watch asks gives %d", w.Code)
	}

	f.down = true
	want("the tool is down", 200, 503)
	now = now.Add(accessFor + time.Second)
	want("the tool is down for longer", 200, 503)
	before = f.asked
	get("GET")
	if f.asked != before {
		t.Error("each request asks a tool that doesn't answer")
	}
	now = now.Add(lookFor)
	want("the tool is down for hours", 401, 503)

	f.down, f.can = false, adapter.CanNothing
	now = now.Add(accessFor)
	want("lost access", 401, 401)
}

func TestThePasswordStillWorks(t *testing.T) {
	_, _, b := signingIn(t)
	if w := b.do("GET", "/with-password"); w.Code != 401 || w.Header().Get("WWW-Authenticate") == "" {
		t.Errorf("the browser isn't asked for it: %d", w.Code)
	}
	if w := b.do("GET", "/with-password", withPassword); w.Code != 303 || w.Header().Get("Location") != "/" {
		t.Errorf("got %d", w.Code)
	}
	if w := b.do("GET", engine.AskedPath, withPassword); w.Code != 200 || w.Body.String() != "bob" {
		t.Errorf("trib watch gets %d %s", w.Code, w.Body)
	}
	b.signIn(t, "", "right")
	for path, method := range map[string]string{engine.AskedPath: "GET", engine.WatchPath: "GET", engine.NewsPath: "POST", engine.OutputPath: "POST", "/added-later": "POST"} {
		if w := b.do(method, path); w.Code != 401 {
			t.Errorf("a person can pass for trib watch at %s", path)
		}
	}
	if w := b.do("GET", "/status.json", withPassword); w.Body.String() != "ann verified" {
		t.Errorf("who signed in counts, not %s", w.Body)
	}
}

func TestThePageSaysWhoLooks(t *testing.T) {
	index := []byte(`<html ` + personMark + `>`)
	for want, v := range map[string]visitor{
		`<html data-person="">`:                   {name: "ann", can: mayPromote},
		`<html data-person="ann">`:                {name: "ann", can: mayPromote, verified: true},
		`<html data-person="a&#34;b" data-looks>`: {name: `a"b`, can: mayLook, verified: true},
	} {
		if got := string(signedInAs(index, v)); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	page, err := Files().Open("index.html")
	if err != nil {
		t.Fatal(err)
	}
	if text, _ := io.ReadAll(page); !strings.Contains(string(text), personMark) {
		t.Error("the page has no place for it")
	}
}

func TestWhoAskedForIt(t *testing.T) {
	for want, v := range map[string]*visitor{
		"bob on the page":                    nil, // nobody can sign in here
		"bob on the page, with the password": {name: "bob", can: mayPromote},
		"ann on the page":                    {name: "ann", can: mayPromote, verified: true},
	} {
		r := httptest.NewRequest("POST", "/promote", nil)
		withPassword(r)
		if v != nil {
			r = r.WithContext(context.WithValue(r.Context(), visitorKey{}, *v))
		}
		if got := askedBy(r); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
