package server

import (
	"compress/gzip"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

// takesGzip says whether whoever asks can read a compressed answer.
func takesGzip(r *http.Request) bool {
	for _, value := range r.Header.Values("Accept-Encoding") {
		for part := range strings.SplitSeq(value, ",") {
			coding, params, _ := strings.Cut(part, ";")
			if strings.TrimSpace(coding) != "gzip" {
				continue
			}
			q, given := strings.CutPrefix(strings.TrimSpace(params), "q=")
			weight, err := strconv.ParseFloat(q, 64)
			return !given || err == nil && weight > 0
		}
	}
	return false
}

// zippers are used again, since each takes most of a megabyte.
var zippers = sync.Pool{New: func() any {
	z, _ := gzip.NewWriterLevel(nil, gzip.BestSpeed) // that level exists
	return z
}}

// compressed compresses what the page asks for. That is mostly JSON, which gets about eight
// times smaller. Commands that listen get theirs a line at a time, and as it is.
func compressed(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !takesGzip(r) || r.Method != http.MethodGet {
			h.ServeHTTP(w, r)
			return
		}
		z := &zipWriter{ResponseWriter: w}
		defer z.close()
		h.ServeHTTP(z, r)
	})
}

type zipWriter struct {
	http.ResponseWriter
	begun bool
	zip   *gzip.Writer // nil if this answer isn't compressed
}

func (w *zipWriter) WriteHeader(code int) {
	// What comes before the answer itself, such as 103, says nothing about that.
	if code >= 200 && !w.begun {
		w.begun = true
		h := w.Header()
		kind, _, _ := strings.Cut(h.Get("Content-Type"), ";")
		switch kind {
		case "application/json", "text/event-stream", "text/html", "text/plain":
			if code == http.StatusNoContent || code == http.StatusPartialContent || code == http.StatusNotModified || h.Get("Content-Encoding") != "" {
				break
			}
			h.Set("Content-Encoding", "gzip")
			h.Add("Vary", "Accept-Encoding")
			h.Del("Content-Length")
			w.zip = zippers.Get().(*gzip.Writer)
			w.zip.Reset(w.ResponseWriter)
		}
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *zipWriter) Write(data []byte) (int, error) {
	if !w.begun {
		if w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", http.DetectContentType(data))
		}
		w.WriteHeader(http.StatusOK)
	}
	if w.zip != nil {
		return w.zip.Write(data)
	}
	return w.ResponseWriter.Write(data)
}

// FlushError sends what there is, so that news doesn't wait for more of it.
func (w *zipWriter) FlushError() error {
	if !w.begun {
		w.WriteHeader(http.StatusOK)
	}
	if w.zip != nil {
		if err := w.zip.Flush(); err != nil {
			return err
		}
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

// Unwrap lets http.ResponseController set deadlines.
func (w *zipWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *zipWriter) close() {
	if w.zip == nil {
		return
	}
	w.zip.Close() // if this fails, whoever asked is gone
	w.zip.Reset(nil)
	zippers.Put(w.zip)
	w.zip = nil
}
