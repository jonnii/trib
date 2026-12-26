package design

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jonnii/trib/internal/httpx"
)

// The page's own tests are written for `node --test`, but where checks run there is a browser
// and no Node. So each file runs in the browser, in a worker of its own, see testdata/units.js.
func TestPageUnits(t *testing.T) {
	browser := open(t, findBrowser(t))
	files, err := filepath.Glob("../*.test.mjs")
	if err != nil || len(files) == 0 {
		t.Fatalf("found no tests of the page: %v", err)
	}
	// The modules that Node has built in, which are in one file here.
	builtin := strings.NewReplacer(`"node:test"`, `"/units/node.js"`, `"node:assert/strict"`, `"/units/node.js"`)
	mux := http.NewServeMux()
	mux.Handle("/web/", http.StripPrefix("/web/", http.FileServer(http.Dir("../web"))))
	mux.Handle("/units/", http.StripPrefix("/units/", http.FileServer(http.Dir("testdata"))))
	for _, file := range files {
		text, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		mux.HandleFunc("/"+filepath.Base(file), func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/javascript")
			builtin.WriteString(w, string(text))
		})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpx.PageHeaders(w.Header(), "'none'")
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	stuck := false // the others would wait just as long, for the same reason
	for _, file := range files {
		name := filepath.Base(file)
		t.Run(name, func(t *testing.T) {
			faults, err := browser.faults(srv.URL+"/units/units.html?file="+name, 800, 600)
			if err != nil {
				stuck = true
				t.Fatal(err)
			}
			for _, f := range faults {
				t.Error(f)
			}
		})
		if stuck {
			t.Fatal("left out the rest, because this one can’t be opened")
		}
	}
}
