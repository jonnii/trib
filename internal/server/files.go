package server

import (
	"bytes"
	"compress/gzip"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// versioned is where the page asks for its files. The version is in their address, so a
// browser can keep them until there is another one.
const versioned = "v/"

type pageFile struct {
	kind         string
	data, zipped []byte
}

// readFiles compresses the page's files once, for everybody who asks.
func readFiles(files fs.FS) (map[string]pageFile, error) {
	all := map[string]pageFile{}
	err := fs.WalkDir(files, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		f := pageFile{kind: mime.TypeByExtension(path.Ext(name)), data: data}
		if f.kind == "" {
			f.kind = http.DetectContentType(data)
		}
		var zipped bytes.Buffer
		z, _ := gzip.NewWriterLevel(&zipped, gzip.BestCompression) // that level exists
		if _, err := z.Write(data); err != nil {
			return err
		}
		if err := z.Close(); err != nil {
			return err
		}
		if zipped.Len() < len(data) {
			f.zipped = zipped.Bytes()
		}
		all[name] = f
		return nil
	})
	return all, err
}

// serveVersioned answers for the files of one version. A tab from before asks for another one
// and gets what there is, but its browser must not keep that under the old address.
func serveVersioned(files map[string]pageFile, version string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		f, ok := files[r.PathValue("file")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		if r.PathValue("version") == version {
			h.Set("Cache-Control", "private, max-age=31536000, immutable")
		}
		h.Set("Content-Type", f.kind)
		h.Add("Vary", "Accept-Encoding")
		data := f.data
		if f.zipped != nil && takesGzip(r) {
			h.Set("Content-Encoding", "gzip")
			data = f.zipped
		}
		h.Set("Content-Length", strconv.Itoa(len(data)))
		w.Write(data)
	}
}

var (
	importsScript = regexp.MustCompile(`(?:from|import)\s+"(\.\.?/[^"]+\.js)"`)
	importsStyle  = regexp.MustCompile(`@import "([^"]+\.css)"`)
)

// needed lists a file and all that it imports, directly or not.
func needed(files map[string]pageFile, first string, imports *regexp.Regexp) []string {
	list, seen := []string{first}, map[string]bool{first: true}
	for i := 0; i < len(list); i++ {
		for _, m := range imports.FindAllSubmatch(files[list[i]].data, -1) {
			name := path.Join(path.Dir(list[i]), string(m[1]))
			if _, ok := files[name]; ok && !seen[name] {
				seen[name] = true
				list = append(list, name)
			}
		}
	}
	return list
}

// withFiles has the page ask for its files by version, and for all of them at once. Otherwise a
// browser only finds out what a file imports once it has that file, and waits again each time.
func withFiles(index []byte, files map[string]pageFile, version string) []byte {
	at := `="./` + versioned + version + "/"
	page := strings.ReplaceAll(string(index), `="./`, at)
	var links strings.Builder
	for _, name := range needed(files, "page.css", importsStyle)[1:] {
		links.WriteString(`<link rel="preload" as="style" href` + at + name + "\">\n")
	}
	for _, name := range needed(files, "page.js", importsScript)[1:] {
		links.WriteString(`<link rel="modulepreload" href` + at + name + "\">\n")
	}
	before, after, _ := strings.Cut(page, `<link rel="stylesheet"`)
	return []byte(before + links.String() + `<link rel="stylesheet"` + after)
}
