package server

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// places and kinds are the paths that the page has for what people look at. A name follows
// each of the kinds. web/address.js says what they stand for.
var (
	places = []string{"history", "events", "needs", "groups", "away", "environments", "workers", "quarantine",
		"in-progress", "handed-back", "to-approve", "queued", "set-aside", "checking-ahead", "finding-the-cause", "checking-in-parallel", "landing"}
	kinds = []string{"promote", "stages", "commits", "runs", "dials", "workers", "output", "releases"}
)

// addViews has the page answer for all of these.
func addViews(mux *http.ServeMux, page http.HandlerFunc) {
	mux.HandleFunc("GET /{$}", page)
	for _, place := range places {
		mux.HandleFunc("GET /"+place, page)
	}
	for _, kind := range kinds {
		mux.HandleFunc("GET /"+kind+"/{name...}", page)
	}
}

// isView says whether the page is at a path.
func isView(path string) bool {
	path, ok := strings.CutPrefix(path, "/")
	kind, _, named := strings.Cut(path, "/")
	return ok && (path == "" || slices.Contains(places, path) || named && slices.Contains(kinds, kind))
}

// viewOf returns an address within the page, or nothing if that isn't one. So nobody can be
// sent to another site with it.
func viewOf(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || !isView(u.Path) {
		return ""
	}
	return (&url.URL{Path: u.Path, RawQuery: u.RawQuery}).String()
}

// toRoot leads from a path back to where the page's files are. The page can be below another
// path, which only the browser knows.
func toRoot(path string) string {
	if n := strings.Count(path, "/") - 1; n > 0 {
		return strings.Repeat("../", n)
	}
	return "./"
}
