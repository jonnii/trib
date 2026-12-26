// Package design has only a test of how the page looks. It is apart from the server, so that a
// change to the rest of trib doesn't run it again.
package design

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"

	"github.com/jonnii/trib/internal/httpx"
)

// browserVariable names the browser that TestPageDesign opens the page in, or is "find" to
// look for one. Without it that test is left out, because most machines need no browser.
const browserVariable = "TRIB_BROWSER"

// The page measures itself, see ../web/components/design.js. This opens it in the looks that
// people see it in and fails with what it found.
func TestPageDesign(t *testing.T) {
	t.Parallel()
	browser := open(t, findBrowser(t))
	files := http.FileServer(http.Dir("../web"))
	mux := http.NewServeMux()
	mux.Handle("/", files)
	for at, file := range map[string]string{"/page.css": "../web/page.css", "/host/page/page.css": "../web/page.css", "/host/host.css": "../../host/web/host.css"} {
		styles := ownFont(t, file)
		mux.HandleFunc(at, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
			w.Write(styles)
		})
	}
	mux.Handle("/fonts/", http.FileServer(http.Dir("testdata")))
	// The page of trib host has the same styles, so it can break by a change to them.
	mux.Handle("/host/", http.StripPrefix("/host/", http.FileServer(http.Dir("../../host/web"))))
	mux.Handle("/host/page/", http.StripPrefix("/host/page/", files))
	for name, file := range map[string]string{"check.html": "host.html", "check.js": "host.js"} {
		mux.HandleFunc("/host/"+name, func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "testdata/"+file) })
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpx.PageHeaders(w.Header(), "'none'")
		w.Header().Set("Content-Security-Policy", w.Header().Get("Content-Security-Policy")+"; font-src 'self'")
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	type size struct{ width, height int }
	wide, phone, full := size{1280, 900}, size{390, 844}, size{1440, 900}
	const shaky = "test+test+TestWorkAloneIsTriedUntilThereIsAnAnswer"
	stuck := false // the others would wait just as long, for the same reason
	for _, look := range []struct {
		name, path string
		size       size
	}{
		{"parts, light", "components/?check&theme=light", wide},
		{"parts, dark", "components/?check&theme=dark", wide},
		{"parts, phone", "components/?check&width=phone", phone},
		{"environments", "components/whole.html?check&state=environments&at=environments", wide},
		{"review a candidate", "components/whole.html?check&press&state=environments&at=environments", phone},
		{"environments, dark phone", "components/whole.html?check&state=environments&at=environments&theme=dark&open=checks+production", phone},
		{"healthy", "components/whole.html?check&state=healthy", wide},
		{"healthy, phone", "components/whole.html?check&state=healthy", phone},
		{"one piece is queued, phone", "components/whole.html?check&state=one", phone},
		{"busy", "components/whole.html?check&state=busy", wide},
		{"paused", "components/whole.html?check&state=paused", wide},
		{"paused, phone", "components/whole.html?check&state=paused", phone},
		{"busy, dark", "components/whole.html?check&state=busy&theme=dark", wide},
		{"three columns", "components/whole.html?check&state=busy", full},
		{"three columns at their narrowest, broken", "components/whole.html?check&state=broken", size{1344, 900}},
		{"three columns, hotfix is ready", "components/whole.html?check&state=hotfixReady", full},
		{"three columns, behind a dial", "components/whole.html?check&state=busy&at=dials/wait", full},
		{"three columns, pressing", "components/whole.html?check&press&state=busy", full},
		{"a very wide screen, dark", "components/whole.html?check&state=busy&away&theme=dark", size{2560, 1300}},
		{"work waits long, phone", "components/whole.html?check&state=slow", phone},
		{"many stages at one commit", "components/whole.html?check&press&state=manyStages", full},
		{"many stages at one commit, dark phone", "components/whole.html?check&state=manyStages&theme=dark", phone},
		{"all of them, phone", "components/whole.html?check&state=manyStages&open=labels", phone},
		{"nothing lands", "components/whole.html?check&state=outage", wide},
		{"nothing lands, phone", "components/whole.html?check&state=outage", phone},
		{"busy, phone", "components/whole.html?check&state=busy", phone},
		{"trib watch is away, phone", "components/whole.html?check&state=silent", phone},
		{"no answer about some work", "components/whole.html?check&state=unanswered", wide},
		{"slow and back after a while, phone", "components/whole.html?check&state=slow&away", phone},
		{"broken", "components/whole.html?check&state=broken", wide},
		{"broken, phone", "components/whole.html?check&state=broken", phone},
		{"quarantine", "components/whole.html?check&state=quarantine", wide},
		{"hotfix is ready", "components/whole.html?check&state=hotfixReady", wide},
		{"hotfix is ready, phone", "components/whole.html?check&state=hotfixReady", phone},
		{"by session", "components/whole.html?check&state=busy&by=session", wide},
		{"by session, dark phone", "components/whole.html?check&state=busy&theme=dark&at=groups&by=session", phone},
		{"lanes by folder, phone", "components/whole.html?check&state=busy&by=folder", phone},
		{"100 sessions", "components/whole.html?check&state=manySessions&by=session", wide},
		{"100 sessions, dark phone", "components/whole.html?check&state=manySessions&by=session&theme=dark", phone},
		{"lanes by person", "components/whole.html?check&state=batches&by=author", wide},
		{"pressing", "components/whole.html?check&press&state=busy", wide},
		{"pressing, phone", "components/whole.html?check&press&state=busy", phone},
		{"behind a dial, phone", "components/whole.html?check&state=busy&at=dials/wait", phone},
		{"many workers", "components/whole.html?check&state=manyWorkers&at=landing", full},
		{"all workers, dark phone", "components/whole.html?check&state=manyWorkers&theme=dark&at=workers", phone},
		{"one worker", "components/whole.html?check&state=fourWorkers&at=workers/worker-7f9c", full},
		{"one worker that is gone, dark phone", "components/whole.html?check&state=fourWorkers&theme=dark&at=workers/worker-old", phone},
		{"pressing workers", "components/whole.html?check&press&state=fourWorkers", full},
		{"a few workers, dark phone", "components/whole.html?check&state=fourWorkers&theme=dark&at=landing", phone},
		{"behind a dial, dark", "components/whole.html?check&state=busy&theme=dark&at=dials/checks", wide},
		{"releases", "components/whole.html?check&state=busy&at=releases/production", wide},
		{"tests", "components/whole.html?check&state=busy&at=tests&open=" + shaky, wide},
		{"tests, dark phone", "components/whole.html?check&state=busy&theme=dark&at=tests&open=" + shaky, phone},
		{"releases, dark phone", "components/whole.html?check&state=busy&theme=dark&at=releases/production", phone},
		{"after an absence", "components/whole.html?check&press&state=busy&away", wide},
		{"after an absence, phone", "components/whole.html?check&press&state=busy&away", phone},
		{"what somebody missed", "components/whole.html?check&state=busy&away&at=away", wide},
		{"what somebody missed, dark phone", "components/whole.html?check&state=broken&away&theme=dark&at=away", phone},
		{"trib host", "host/check.html", wide},
		{"trib host, dark", "host/check.html?theme=dark", wide},
		{"trib host, phone", "host/check.html", phone},
	} {
		t.Run(look.name, func(t *testing.T) {
			faults, err := browser.faults(srv.URL+"/"+look.path, look.size.width, look.size.height)
			if err != nil {
				stuck = true
				t.Fatal(err)
			}
			for i, f := range faults {
				if i == 10 {
					t.Errorf("and %d more", len(faults)-i)
					break
				}
				t.Error(f)
			}
		})
		if stuck {
			t.Fatal("left out the rest, because this one can’t be opened")
		}
	}
}

// ownFont returns styles with fonts from testdata in place of the machine's. Words are as
// wide as the font makes them, so without this the test finds something on one machine and
// nothing on another. This font is wider than most, so what fits here fits elsewhere.
func ownFont(t *testing.T, file string) []byte {
	styles, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	own := bytes.ReplaceAll(styles, []byte(" system-ui, sans-serif"), []byte(" check"))
	own = bytes.ReplaceAll(own, []byte(" ui-monospace, monospace"), []byte(" check-code"))
	if bytes.Equal(own, styles) || bytes.Contains(own, []byte("system-ui")) || bytes.Contains(own, []byte("monospace")) {
		t.Fatalf("%s names its fonts in another way than this test knows, so it can't put its own there", file)
	}
	return append(own, `
@font-face { font-family: check; font-weight: 100 500; src: url(/fonts/DejaVuSans.woff2); }
@font-face { font-family: check; font-weight: 600 900; src: url(/fonts/DejaVuSans-Bold.woff2); }
@font-face { font-family: check-code; font-weight: 100 900; src: url(/fonts/DejaVuSansMono.woff2); }
`...)
}

func findBrowser(t *testing.T) string {
	want := os.Getenv(browserVariable)
	if want == "" {
		t.Skipf("needs %s, see mise run test:page", browserVariable)
	}
	if want != "find" {
		return want
	}
	for _, name := range []string{"chromium-headless-shell", "chromium", "google-chrome", "chrome",
		"/opt/pw-browsers/chromium", "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	t.Fatalf("found no Chromium or Chrome. Install one, or name it in %s", browserVariable)
	return ""
}
