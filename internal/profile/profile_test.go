package profile

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTake(t *testing.T) {
	// A test's own directory can be too long for the name of a socket.
	dir, err := os.MkdirTemp("", "trib")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "trib", "watch.sock")
	take := func(kind string) (string, error) {
		var out bytes.Buffer
		err := Take(t.Context(), socket, kind, time.Second, &out)
		return out.String(), err
	}
	if _, err := take("heap"); err == nil {
		t.Error("took a profile of nothing")
	}

	// One that was killed doesn't clean up.
	if err := os.Mkdir(filepath.Dir(socket), 0o755); err != nil {
		t.Fatal(err)
	}
	killed, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket})
	if err != nil {
		t.Fatal(err)
	}
	killed.SetUnlinkOnClose(false)
	killed.Close()

	stop, err := Offer(socket)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(socket); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("others can open the socket: %v, %v", info.Mode(), err)
	}
	if _, err := Offer(socket); err == nil {
		t.Error("a second one took the socket")
	}
	for kind, start := range map[string]string{"cpu": "\x1f\x8b", "heap": "\x1f\x8b", "trace": "go 1.", "goroutines": "goroutine "} {
		if got, err := take(kind); err != nil || !strings.HasPrefix(got, start) {
			t.Errorf("%s: %v, %.20q", kind, err, got)
		}
	}
	if _, err := take("cmdline"); err == nil || !strings.Contains(err.Error(), "cpu, goroutines, heap, trace") {
		t.Error(err)
	}
	stop()
	if _, err := take("heap"); err == nil {
		t.Error("it still answers")
	}
}
