package server

import (
	"bufio"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestThePageAsksForAllItsFilesAtOnce(t *testing.T) {
	files, err := readFiles(fstest.MapFS{
		"page.css":     {Data: []byte("@import \"parts/a.css\";\n")},
		"parts/a.css":  {Data: []byte("a {}")},
		"page.js":      {Data: []byte("import { b } from \"./b.js\";\nimport {\n  c } from \"./parts/c.js\";\n")},
		"b.js":         {Data: []byte("export { c } from \"./parts/c.js\";")},
		"parts/c.js":   {Data: []byte("import \"../d.js\";")},
		"d.js":         {Data: []byte("import \"./page.js\";")},
		"elsewhere.js": {Data: []byte("import \"./b.js\";")},
	})
	if err != nil {
		t.Fatal(err)
	}
	page := string(withFiles([]byte(`<link rel="stylesheet" href="./page.css"><script type="module" src="./page.js"></script>`), files, "abc"))
	want := `<link rel="preload" as="style" href="./v/abc/parts/a.css">
<link rel="modulepreload" href="./v/abc/b.js">
<link rel="modulepreload" href="./v/abc/parts/c.js">
<link rel="modulepreload" href="./v/abc/d.js">
<link rel="stylesheet" href="./v/abc/page.css"><script type="module" src="./v/abc/page.js"></script>`
	if page != want {
		t.Errorf("got\n%s\nwant\n%s", page, want)
	}
}

func TestBrowsersKeepTheFilesOfTheirVersion(t *testing.T) {
	h := handler(t.Context(), nil, "main", "", nil, false, nil)
	get := func(path, takes string) *http.Response {
		r := httptest.NewRequest("GET", path, nil)
		r.Host = "localhost"
		r.Header.Set("Accept-Encoding", takes)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Result()
	}
	body, _ := io.ReadAll(get("/promote/production", "").Body)
	asked := regexp.MustCompile(`(?:href|src)="\.\./(v/[^"]+)"`).FindAllStringSubmatch(string(body), -1)
	if len(asked) < 20 {
		t.Fatalf("the page asks for %d files", len(asked))
	}
	for _, m := range asked {
		plain, zipped := get("/"+m[1], "identity"), get("/"+m[1], "br, gzip")
		if plain.StatusCode != 200 || !strings.Contains(plain.Header.Get("Cache-Control"), "immutable") || plain.Header.Get("Content-Encoding") != "" {
			t.Errorf("%s: got %d %v", m[1], plain.StatusCode, plain.Header)
		}
		want, _ := io.ReadAll(plain.Body)
		var got io.Reader = zipped.Body
		if zipped.Header.Get("Content-Encoding") == "gzip" {
			var err error
			if got, err = gzip.NewReader(got); err != nil {
				t.Fatal(err)
			}
		}
		if text, err := io.ReadAll(got); err != nil || !slices.Equal(text, want) {
			t.Errorf("%s isn't the same when compressed: %v", m[1], err)
		}
	}
	if old := get("/v/0123/page.js", ""); old.StatusCode != 200 || old.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("another version: got %d %v", old.StatusCode, old.Header)
	}
	if none := get("/v/0123/nothing.js", ""); none.StatusCode != 404 {
		t.Errorf("no such file: got %d", none.StatusCode)
	}
}

func TestNewsIsCompressedWithoutWaiting(t *testing.T) {
	next := make(chan string)
	srv := httptest.NewServer(compressed(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		send := stream(w, "text/event-stream")
		for part := range next {
			if err := send(part); err != nil {
				t.Error(err)
			}
		}
	})))
	defer srv.Close()
	go func() { next <- "data: none\n" }() // there is no answer before the first part
	res, err := http.Get(srv.URL)          // it asks for gzip by itself, and reads it
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if !res.Uncompressed {
		t.Error("it came as it is")
	}
	lines := bufio.NewReader(res.Body)
	for i, want := range []string{"data: none\n", "data: one\n", "data: two\n"} {
		if i > 0 {
			next <- want
		}
		if got, err := lines.ReadString('\n'); got != want {
			t.Fatalf("got %q, want %q: %v", got, want, err)
		}
	}
	close(next)
}

func TestWhoTakesGzip(t *testing.T) {
	for header, want := range map[string]bool{"": false, "gzip": true, "deflate, gzip;q=1.0, br": true, "gzip;q=0": false, "br": false, "x-gzip": false} {
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Accept-Encoding", header)
		if got := takesGzip(r); got != want {
			t.Errorf("%q: got %v", header, got)
		}
	}
}
