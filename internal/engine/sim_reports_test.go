package engine

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"os"
	"path/filepath"
	"testing"
)

// Only simulated clones have a private, fixed object layout. Keep the
// real pack and Git path for all other tests, including transport tests.
func simulatedReports(r Repo, newHash func() hash.Hash) reportStorage {
	if found, ok := parties.Load(r.Dir); ok {
		return &simReports{party: found.(*party)}
	}
	return gitReportStorage(r, newHash)
}

type simReports struct {
	party   *party
	objects []simObject
}

type simObject struct {
	id   string
	name string
	data []byte
}

func (s *simReports) add(_ byte, name string, data, id []byte) {
	s.objects = append(s.objects, simObject{hex.EncodeToString(id), name, data})
}

func (s *simReports) store(ctx context.Context) error {
	if s.party.dead.Load() {
		return errDead
	}
	dirs, ok := s.party.repo.gitDirs()
	if !ok {
		return errors.New("missing simulation object directory")
	}
	for _, obj := range s.objects {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := obj.write(filepath.Join(dirs.Common, "objects")); err != nil {
			return err
		}
	}
	return nil
}

// Link a complete file into place, just as copyObject does between clones.
// Other publishers can safely write the same immutable object concurrently.
func (o simObject) write(dir string) error {
	parent := filepath.Join(dir, o.id[:2])
	path := filepath.Join(parent, o.id[2:])
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "report-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	var buf bytes.Buffer
	z := compressors.Get().(*zlib.Writer)
	z.Reset(&buf)
	fmt.Fprintf(z, "%s %d\x00", o.name, len(o.data))
	z.Write(o.data)
	z.Close()
	compressors.Put(z)
	_, err = tmp.Write(buf.Bytes())
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if err := os.Link(tmp.Name(), path); !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

func TestSimulationReportStorage(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		r := Repo{Dir: t.TempDir()}
		if _, err := r.run("init", "-q", "--object-format="+format); err != nil {
			t.Fatal(err)
		}
		p := &party{repo: r}
		parties.Store(r.Dir, p)
		batch := reportBatch{repo: r}
		first := batch.commit("first", "one")
		last := batch.commit("last", "two", first)
		parties.Delete(r.Dir)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := batch.store(ctx); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if _, _, ok := r.object(first); ok {
			t.Fatal("canceled publication wrote objects")
		}
		done := make(chan error, 2)
		for range 2 {
			go func() { done <- batch.store(t.Context()) }()
		}
		for range 2 {
			if err := <-done; err != nil {
				t.Error(err)
			}
		}
		if got, err := r.run("show", last+"^:"+reportFile); err != nil || got != "one" {
			t.Fatal(got, err)
		}
		if got, err := r.run("show", last+":"+reportFile); err != nil || got != "two" {
			t.Fatal(got, err)
		}
		if _, err := r.run("fsck", "--strict", last); err != nil {
			t.Fatal(err)
		}
		p.dead.Store(true)
		if err := batch.store(t.Context()); !errors.Is(err, errDead) {
			t.Fatal(err)
		}
	}
}
