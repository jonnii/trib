// Package profile lets people see what a running trib spends its time and memory on.
package profile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// kinds are the profiles there are, and where Go's handlers have them.
var kinds = map[string]string{
	"cpu":        "/profile",
	"trace":      "/trace",
	"heap":       "/heap",
	"goroutines": "/goroutine?debug=2",
}

// Offer answers Take at a socket until stop is called. Profiles say a lot about a program,
// so they aren't on any network address: only the user that runs this can open the socket,
// and not the one that checks run as, or another site in somebody's browser.
func Offer(socket string) (stop func(), err error) {
	if conn, err := net.Dial("unix", socket); err == nil {
		conn.Close()
		return nil, errors.New("another one runs here, which has them already")
	}
	if err := os.MkdirAll(filepath.Dir(socket), 0o755); err != nil {
		return nil, err
	}
	// One that was killed leaves its socket behind.
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(socket, 0o600); err != nil {
		listener.Close()
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /profile", pprof.Profile)
	mux.HandleFunc("GET /trace", pprof.Trace)
	mux.Handle("GET /heap", pprof.Handler("heap"))
	mux.Handle("GET /goroutine", pprof.Handler("goroutine"))
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(listener)
	return func() { srv.Close() }, nil
}

// Take writes a profile of the program that offers them at a socket. The ones that look at
// what happens do so for as long as over says.
func Take(ctx context.Context, socket, kind string, over time.Duration, out io.Writer) error {
	path, ok := kinds[kind]
	if !ok {
		return fmt.Errorf("there is no profile %q, only %s", kind, strings.Join(Kinds(), ", "))
	}
	if kind == "cpu" || kind == "trace" {
		if over < time.Second || over%time.Second != 0 {
			return errors.New("-for needs whole seconds, and at least one")
		}
		path += fmt.Sprintf("?seconds=%d", int(over.Seconds()))
	}
	client := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "unix", socket)
		},
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://trib"+path, nil)
	if err != nil {
		return err
	}
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		said, _ := io.ReadAll(io.LimitReader(res.Body, 200))
		return fmt.Errorf("%s: %s", res.Status, strings.TrimSpace(string(said)))
	}
	_, err = io.Copy(out, res.Body)
	return err
}

// Kinds are the names of the profiles that Take knows.
func Kinds() []string {
	return slices.Sorted(maps.Keys(kinds))
}
