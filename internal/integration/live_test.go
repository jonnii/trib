package integration

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/engine"
	"github.com/jonnii/trib/internal/server"
)

// lines reads an answer that goes on, line by line.
func lines(t *testing.T, url string) <-chan string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "GET", url, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != 200 {
		t.Fatalf("%s answered %s", url, res.Status)
	}
	t.Cleanup(func() { res.Body.Close() }) // before the server closes, which waits for it
	got := make(chan string, 100)
	go func() {
		defer close(got)
		for s := bufio.NewReader(res.Body); ; {
			line, err := s.ReadString('\n')
			if err != nil {
				return
			}
			got <- strings.TrimSuffix(line, "\n")
		}
	}()
	return got
}

func await(t *testing.T, got <-chan string, want string) string {
	t.Helper()
	for limit := time.After(10 * time.Second); ; {
		select {
		case line, ok := <-got:
			if !ok {
				t.Fatalf("it ended before %q", want)
			}
			if strings.HasPrefix(line, want) {
				return line
			}
		case <-limit:
			t.Fatalf("no %q", want)
		}
	}
}

// A page that people look at hears of what is new without asking, and keeps being told for
// longer than the server allows a request to take.
func TestPageHearsWhatIsNew(t *testing.T) {
	f, dir := pageRepo(t)
	srv := httptest.NewUnstartedServer(server.Handler(context.Background(), f, "main", ""))
	srv.Config.ReadTimeout = 300 * time.Millisecond
	srv.Start()
	t.Cleanup(srv.Close)
	got := lines(t, srv.URL+"/live")
	await(t, got, "event: status")
	var s engine.Snapshot
	if err := json.Unmarshal([]byte(strings.TrimPrefix(await(t, got, "data: "), "data: ")), &s); err != nil || len(s.Commits) != 1 {
		t.Fatalf("got %+v: %v", s, err)
	}
	watcher := lines(t, srv.URL+engine.WatchPath)
	await(t, watcher, `{"kind":"none"}`)
	time.Sleep(700 * time.Millisecond)

	cmd := exec.Command("git", "-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-q", "--allow-empty", "-m", "second")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	res, err := http.Post(srv.URL+engine.NewsPath, "", nil)
	if err != nil || res.StatusCode != http.StatusNoContent {
		t.Fatalf("got %v: %v", res, err)
	}
	res.Body.Close()
	if line := await(t, got, "data: {"); !strings.Contains(line, `"second"`) {
		t.Errorf("got %s", line)
	}
}
