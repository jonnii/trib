package engine

import (
	"errors"
	"testing"
)

func TestPublicationResult(t *testing.T) {
	failed := errors.New("push failed")
	for _, tc := range []struct {
		name, tip, remote string
		try               int
		retry             bool
		want              error
	}{
		{"unchanged", "new", "old", 0, false, failed},
		{"reports only", "old", "old", 0, false, failed},
		{"lost reply", "new", "new", 0, false, nil},
		{"other writer", "new", "other", 0, true, nil},
		{"exhausted retries", "new", "other", maxEventRetries, false, failed},
		{"lost final reply", "new", "new", maxEventRetries, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			retry, err := publicationResult("old", tc.tip, tc.remote, tc.try, failed)
			if retry != tc.retry || !errors.Is(err, tc.want) {
				t.Fatalf("retry=%t err=%v, want %t %v", retry, err, tc.retry, tc.want)
			}
		})
	}
}

func TestPublicationStoresOnePack(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			r := Repo{Dir: t.TempDir()}
			if _, err := r.run("init", "-q", "--object-format="+format); err != nil {
				t.Fatal(err)
			}
			log := newEventLog(r, "main")
			reports := map[string]string{}
			prepare := func(events []Event, runs int) *publication {
				t.Helper()
				before := gitRuns(r.Dir)
				p, err := log.preparePublication(t.Context(), events, nil, reports)
				if err != nil {
					t.Fatal(err)
				}
				if got := gitRuns(r.Dir) - before; got != runs {
					t.Fatalf("ran Git %d times, want %d", got, runs)
				}
				return p
			}
			prepare(nil, 0)
			events := changing(nil, "queue/main", []byte(`{"n":1}`))
			events = append(events, changing(nil, "live/fast", []byte(`{"n":2}`))...)
			p := prepare(events, 1)
			if len(p.tx) != 3 {
				t.Fatalf("updates = %v", p.tx)
			}
			for _, update := range p.tx {
				if _, err := r.run("cat-file", "blob", update.New+":"+reportFile); err != nil {
					t.Fatal(err)
				}
			}
			log.tip = p.tip
			retry := prepare(events, 1)
			if parent, err := r.run("rev-parse", retry.tip+"^"); err != nil || parent != p.tip {
				t.Fatalf("parent = %s, %v, want %s", parent, err, p.tip)
			}
			if _, err := r.run("fsck", "--strict", "--no-dangling"); err != nil {
				t.Fatal(err)
			}
		})
	}
}
