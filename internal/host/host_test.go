package host_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/cli"
	"github.com/jonnii/trib/internal/host"
)

// The tests run this program as trib, since a host runs one for each project.
func TestMain(m *testing.M) {
	if os.Getenv("TRIB_TEST_HOST") != "" && len(os.Args) == 1 {
		connector.Main()
		return
	}
	if os.Getenv("TRIB_TEST_HOST") != "" && len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-test.") {
		cli.Main()
		return
	}
	os.Setenv("TRIB_TEST_HOST", "yes")
	os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	os.Setenv("XDG_CACHE_HOME", os.TempDir())
	os.Exit(m.Run())
}

const password = "a password for the page"

type output struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.Write(p)
}

func (o *output) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.b.String()
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=a", "-c", "user.email=a@example.invalid"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// project makes a repository with one check, and returns its address and a clone.
func project(t *testing.T, check string) (url, clone string) {
	t.Helper()
	url, clone = filepath.Join(t.TempDir(), "project.git"), filepath.Join(t.TempDir(), "clone")
	git(t, ".", "init", "-q", "--bare", "-b", "main", url)
	git(t, ".", "clone", "-q", url, clone)
	config := "checks:\n  good: " + check + "\nstages:\n  - name: fast\n    checks: [good]\n"
	if err := os.WriteFile(filepath.Join(clone, "trib.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, clone, "add", ".")
	git(t, clone, "commit", "-q", "-m", "first")
	git(t, clone, "push", "-q", "origin", "HEAD:main")
	return url, clone
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(40 * time.Second); !ok(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never happened: " + what)
		}
	}
}

func open(t *testing.T, dir string, out io.Writer) *host.Host {
	t.Helper()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	h, err := host.Open(host.Options{Dir: dir, Password: password, Out: out, Program: program, Connector: program})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func started(t *testing.T) (*host.Host, *httptest.Server) {
	t.Helper()
	out := new(output)
	h := open(t, t.TempDir(), out)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); h.Run(ctx) }()
	srv := httptest.NewServer(h.Handler())
	t.Cleanup(func() {
		stop()
		<-done
		srv.CloseClientConnections()
		srv.Close()
		if t.Failed() {
			t.Log(out)
		}
	})
	return h, srv
}

func ask(t *testing.T, method, url, password, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if password != "" {
		req.SetBasicAuth("ann", password)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	said, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(said)
}

// work starts a worker the way that the page says to.
func work(t *testing.T, h *host.Host, address, name string) {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	program, _ := os.Executable()
	cmd := exec.Command(program, "work", "-for", address+"/p/"+name)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TRIB_WORK_PASSWORD="+h.WorkPassword(name))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
}

func TestProjectsAreCheckedAndLandApart(t *testing.T) {
	h, srv := started(t)
	one, clone := project(t, "test ! -e broken")
	two, _ := project(t, "'true'")
	for name, url := range map[string]string{"one": one, "two": two} {
		if code, said := ask(t, "PUT", srv.URL+"/projects/"+name, password, `{"url": "`+url+`"}`); code != http.StatusNoContent {
			t.Fatal(code, said)
		}
		work(t, h, srv.URL, name)
	}
	passed := func(url string) bool {
		return exec.Command("git", "ls-remote", "--exit-code", url, "refs/tags/confidence/fast").Run() == nil
	}
	eventually(t, "both pass", func() bool { return passed(one) && passed(two) })
	eventually(t, "the hosted watcher reports that it only checks", func() bool {
		code, said := ask(t, "GET", srv.URL+"/p/one/status.json", password, "")
		return code == http.StatusOK && strings.Contains(said, `"hosted":true`) && strings.Contains(said, `"only_checks":true`)
	})

	// Landing is off until someone turns it on.
	git(t, clone, "checkout", "-q", "-b", "more")
	git(t, clone, "commit", "-q", "--allow-empty", "-m", "more")
	program, _ := os.Executable()
	land := func(wait string) (string, error) {
		cmd := exec.Command(program, "land", "-wait", wait)
		cmd.Dir = clone
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=a", "GIT_COMMITTER_NAME=a", "GIT_AUTHOR_EMAIL=a@example.invalid", "GIT_COMMITTER_EMAIL=a@example.invalid")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if said, err := land("0"); err != nil || !strings.Contains(said, "queued, but landing is off") {
		t.Fatalf("handing over: %v\n%s", err, said)
	}
	if code, said := ask(t, "PUT", srv.URL+"/projects/one", password, `{"url": "`+one+`", "landing": true}`); code != http.StatusNoContent {
		t.Fatal(code, said)
	}
	eventually(t, "it lands", func() bool {
		said, err := land("5s")
		return err == nil && strings.Contains(said, "landed on main")
	})

	// Without a project, its page and clone are gone, and the other one goes on.
	if code, said := ask(t, "DELETE", srv.URL+"/projects/two", password, ""); code != http.StatusNoContent {
		t.Fatal(code, said)
	}
	if code, _ := ask(t, "GET", srv.URL+"/p/two/", password, ""); code != http.StatusNotFound {
		t.Error("the page of two:", code)
	}
	if _, err := os.Stat(h.Clone("two")); !os.IsNotExist(err) {
		t.Error(err)
	}
	if code, _ := ask(t, "GET", srv.URL+"/p/one/", password, ""); code != http.StatusOK {
		t.Error("the page of one:", code)
	}
}

func TestOneProjectsPasswordDoesntOpenAnother(t *testing.T) {
	h, srv := started(t)
	url, _ := project(t, "'true'")
	for _, name := range []string{"one", "two"} {
		if err := h.Put(host.Project{Name: name, URL: url}); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "both run", func() bool {
		_, a := h.At("one")
		_, b := h.At("two")
		return a == "" && b == ""
	})
	refs := "/work/git/info/refs?service=git-upload-pack"
	eventually(t, "a worker of one gets in", func() bool {
		code, _ := ask(t, "GET", srv.URL+"/p/one"+refs, h.WorkPassword("one"), "")
		return code == http.StatusOK
	})
	for _, tt := range []struct{ method, path, password string }{
		{"GET", "/p/two" + refs, h.WorkPassword("one")},
		{"GET", "/p/two" + refs, password},
		{"GET", "/p/missing" + refs, h.WorkPassword("one")},
		{"GET", "/p/one" + refs, ""},
		{"GET", "/p/one/status.json", h.WorkPassword("one")},
		{"GET", "/p/one/", h.Within()[:20]},
		{"GET", "/projects.json", h.WorkPassword("one")},
		{"GET", "/projects.json", ""},
		{"GET", "/p/missing/", ""},
		{"GET", "/p/one/x/../work/../status.json", ""},
		{"DELETE", "/projects/one", h.WorkPassword("one")},
	} {
		if code, said := ask(t, tt.method, srv.URL+tt.path, tt.password, ""); code != http.StatusUnauthorized {
			t.Errorf("%s %s with %q: %d %s", tt.method, tt.path, tt.password, code, said)
		}
	}
	// Another site can have the browser send this, with the password that it knows.
	req, _ := http.NewRequest("DELETE", srv.URL+"/projects/one", nil)
	req.SetBasicAuth("ann", password)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusForbidden || len(h.Projects()) != 2 {
		t.Error("another site can remove projects:", res.Status)
	}
}

// Whatever answers without a password has to say the same about a project that runs, one that
// can't and one that isn't there.
func TestStrangersDontLearnAboutProjects(t *testing.T) {
	h, srv := started(t)
	url, _ := project(t, "'true'")
	for name, url := range map[string]string{"running": url, "broken": filepath.Join(t.TempDir(), "hidden.git")} {
		if err := h.Put(host.Project{Name: name, URL: url}); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "one runs and the other says why it can't", func() bool {
		_, running := h.At("running")
		_, broken := h.At("broken")
		return running == "" && strings.Contains(broken, "hidden.git")
	})
	eventually(t, "the page of the first answers", func() bool {
		code, _ := ask(t, "GET", srv.URL+"/p/running/health", password, "")
		return code == http.StatusOK
	})
	for _, method := range []string{"GET", "POST", "PUT", "DELETE"} {
		for _, path := range []string{
			"", "/", "/health", "/version", "/status.json", "/live", "/metrics", "/hooks/forge", "/hooks/other", "/news",
			"/work/", "/work/ask", "/work/git/info/refs?service=git-upload-pack", "/x/../hooks/forge",
		} {
			for _, given := range []string{"", "guess"} {
				asked := func(name string) string {
					code, said := ask(t, method, srv.URL+"/p/"+name+path, given, "{}")
					return strings.ReplaceAll(fmt.Sprint(code, " ", said), name, "NAME")
				}
				absent := asked("nowhere")
				for _, name := range []string{"running", "broken"} {
					if got := asked(name); got != absent {
						t.Errorf("%s /p/%s%s with %q: %q, but %q for one that isn't there", method, name, path, given, got, absent)
					}
				}
				if strings.HasPrefix(absent, "2") {
					t.Errorf("%s /p/nowhere%s with %q: %s", method, path, given, absent)
				}
			}
		}
	}
}

func TestAProjectThatCantRunSaysWhy(t *testing.T) {
	h, srv := started(t)
	if err := h.Put(host.Project{Name: "gone", URL: filepath.Join(t.TempDir(), "gone.git")}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "it says why", func() bool {
		_, said := ask(t, "GET", srv.URL+"/projects.json", password, "")
		return strings.Contains(said, "couldn't clone")
	})
	if code, _ := ask(t, "GET", srv.URL+"/p/gone/", password, ""); code != http.StatusServiceUnavailable {
		t.Error(code)
	}
}

func TestProgramsStartAgain(t *testing.T) {
	h, srv := started(t)
	url, _ := project(t, "'true'")
	if err := h.Put(host.Project{Name: "one", URL: url}); err != nil {
		t.Fatal(err)
	}
	up := func() bool {
		code, _ := ask(t, "GET", srv.URL+"/p/one/health", password, "")
		return code == http.StatusOK
	}
	eventually(t, "it runs", up)
	page, _ := h.At("one")
	out, err := exec.Command("pkill", "-KILL", "-f", "serve -hosted -addr "+page).CombinedOutput()
	if err != nil {
		t.Skip("no pkill:", err, string(out))
	}
	eventually(t, "it runs again", func() bool { now, _ := h.At("one"); return now != page && up() })
}

func TestSettingsStay(t *testing.T) {
	dir := t.TempDir()
	h := open(t, dir, io.Discard)
	want := host.Project{Name: "one", URL: "git@example.com:a/b.git", Landing: true}
	if err := h.Put(want); err != nil {
		t.Fatal(err)
	}
	again := open(t, dir, io.Discard)
	if got := again.Projects(); len(got) != 1 || got[0] != want || again.WorkPassword("one") != h.WorkPassword("one") {
		t.Errorf("%+v", got)
	}
	if info, err := os.Stat(filepath.Join(dir, host.SettingsFile)); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("others can read the settings: %v %v", info.Mode(), err)
	}
	if err := h.Put(host.Project{Name: "one", URL: "git@example.com:a/other.git"}); err == nil {
		t.Error("a project became another one")
	}
}

func TestWhatAProjectCanBe(t *testing.T) {
	for url, ok := range map[string]bool{
		"https://example.com/a/b.git": true, "ssh://git@example.com/a/b": true, "git@example.com:a/b.git": true, "/srv/b.git": true,
		"": false, "b": false, "ext::sh -c x": false, "ext::x": false, "--upload-pack=x": false, "http://example.com/a": false,
		"https://a:secret@example.com/a/b": false, "https://example.com": false,
	} {
		if err := (host.Project{Name: "a", URL: url}).Validate(); (err == nil) != ok {
			t.Errorf("%q: %v", url, err)
		}
	}
	for _, name := range []string{"", "..", "A", "a/b", "-a"} {
		if (host.Project{Name: name, URL: "/x"}).Validate() == nil {
			t.Errorf("%q can be a name", name)
		}
	}
}
