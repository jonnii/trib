// Package design has only a test of how the page looks. It is apart from the server, so that a
// change to the rest of trib doesn't run it again.
package design

import (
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
	browser := open(t, findBrowser(t))
	files := http.FileServer(http.Dir("../web"))
	mux := http.NewServeMux()
	mux.Handle("/", files)
	// The page of trib host has the same styles, so it can break by a change to them.
	mux.Handle("/host/", http.StripPrefix("/host/", http.FileServer(http.Dir("../../host/web"))))
	mux.Handle("/host/page/", http.StripPrefix("/host/page/", files))
	for name, file := range map[string]string{"check.html": "host.html", "check.js": "host.js"} {
		mux.HandleFunc("/host/"+name, func(w http.ResponseWriter, r *http.Request) { http.ServeFile(w, r, "testdata/"+file) })
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpx.PageHeaders(w.Header(), "'none'")
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	type size struct{ width, height int }
	wide, phone := size{1280, 900}, size{390, 844}
	for _, look := range []struct {
		name, path string
		size       size
	}{
		{"parts, light", "components/?check&theme=light", wide},
		{"parts, dark", "components/?check&theme=dark", wide},
		{"parts, phone", "components/?check&width=phone", phone},
		{"healthy", "components/whole.html?check&state=healthy", wide},
		{"busy", "components/whole.html?check&state=busy", wide},
		{"busy, dark", "components/whole.html?check&state=busy&theme=dark", wide},
		{"work waits long, phone", "components/whole.html?check&state=slow", phone},
		{"nothing lands", "components/whole.html?check&state=outage", wide},
		{"nothing lands, phone", "components/whole.html?check&state=outage", phone},
		{"busy, phone", "components/whole.html?check&state=busy", phone},
		{"broken", "components/whole.html?check&state=broken", wide},
		{"broken, phone", "components/whole.html?check&state=broken", phone},
		{"quarantine", "components/whole.html?check&state=quarantine", wide},
		{"hotfix is ready", "components/whole.html?check&state=hotfixReady", wide},
		{"hotfix is ready, phone", "components/whole.html?check&state=hotfixReady", phone},
		{"pressing", "components/whole.html?check&press&state=busy", wide},
		{"pressing, phone", "components/whole.html?check&press&state=busy", phone},
		{"behind a dial, phone", "components/whole.html?check&state=busy&show=dial+wait", phone},
		{"behind a dial, dark", "components/whole.html?check&state=busy&theme=dark&show=dial+checks", wide},
		{"trib host", "host/check.html", wide},
		{"trib host, dark", "host/check.html?theme=dark", wide},
		{"trib host, phone", "host/check.html", phone},
	} {
		t.Run(look.name, func(t *testing.T) {
			faults, err := browser.faults(srv.URL+"/"+look.path, look.size.width, look.size.height)
			if err != nil {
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
	}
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
