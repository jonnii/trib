package engine

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"slices"
	"sync"
	"unicode/utf8"
)

// The output of a check that runs goes from the worker to trib watch as it is printed, and
// waits there. It isn't in the repository, because everyone who can read that could read it
// too. If somebody looks at it on the page, the page asks trib watch for it, and trib watch
// then sends what there is and what comes. See page.go for how the two talk.

const (
	// mostTape is how much of what a check printed last trib keeps while it runs.
	mostTape = 64 << 10
	// mostTapes is how many checks that is for. The ones that started last count.
	mostTapes = 40
)

// Tape is the end of what a check has printed so far. Positions count all of it, so whoever
// reads now and then can tell whether something in between is gone. The zero Tape is empty,
// and a nil one keeps nothing.
type Tape struct {
	id string

	mu   sync.Mutex
	data []byte
	end  int64         // how much was printed in all
	more chan struct{} // closed when there is more, if somebody waits for that
}

func (t *Tape) Write(p []byte) (int, error) {
	if t != nil && len(p) > 0 {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.add(p)
	}
	return len(p), nil
}

// add needs the lock.
func (t *Tape) add(p []byte) {
	t.end += int64(len(p))
	t.data = append(t.data, p...)
	if cut := len(t.data) - mostTape; cut > 0 {
		// What is left starts with a whole line, if they aren't very long.
		if line := bytes.IndexByte(t.data[cut:min(cut+1<<10, len(t.data))], '\n'); line >= 0 {
			cut += line + 1
		}
		for cut < len(t.data) && !utf8.RuneStart(t.data[cut]) {
			cut++
		}
		t.data = slices.Delete(t.data, 0, cut)
	}
	if t.more != nil {
		close(t.more)
		t.more = nil
	}
}

// begin says that the command starts. That can be again: after it failed with files kept from
// earlier runs, or because its worker went away or had to make room.
func (t *Tape) begin() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.data) > 0 {
		line := "--- starts again ---\n"
		if t.data[len(t.data)-1] != '\n' {
			line = "\n" + line
		}
		t.add([]byte(line))
	}
}

// Put adds text that is from that position of another tape. If this one ends elsewhere, it
// starts over with it.
func (t *Tape) Put(from int64, text string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if from != t.end {
		t.data, t.end = nil, from
	}
	t.add([]byte(text))
}

// Since returns what came after a position, and the positions where that starts and ends. It
// starts later if that part isn't kept any more. The channel is closed when there is more.
// Each byte that isn't text is a question mark.
func (t *Tape) Since(at int64) (text string, from, to int64, more <-chan struct{}) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.more == nil {
		t.more = make(chan struct{})
	}
	from = t.end - int64(len(t.data))
	if at >= from && at <= t.end {
		from = at
	}
	data := bytes.Clone(t.data[len(t.data)-int(t.end-from):])
	// The rest of the last character may be on its way.
	for i := 1; i < utf8.UTFMax && i <= len(data); i++ {
		if last := data[len(data)-i:]; utf8.RuneStart(last[0]) {
			if !utf8.FullRune(last) {
				data = data[:len(data)-i]
			}
			break
		}
	}
	for i := 0; i < len(data); {
		r, size := utf8.DecodeRune(data[i:])
		if r == utf8.RuneError && size == 1 {
			data[i] = '?'
		}
		i += size
	}
	return string(data), from, from + int64(len(data)), t.more
}

// tapes has those of the checks that ran last. A nil one has none.
type tapes struct {
	mu   sync.Mutex
	last []*Tape // the one that started last is at the end
}

// open returns the tape for a job. The same job has the same one each time, so that everyone
// who waits for it can say which that is.
func (ts *tapes) open(job Job) *Tape {
	if ts == nil {
		return nil
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%+v", executionOf(job)))
	id := fmt.Sprintf("%x", sum[:8])
	ts.mu.Lock()
	defer ts.mu.Unlock()
	t := &Tape{id: id}
	if i := slices.IndexFunc(ts.last, func(t *Tape) bool { return t.id == id }); i >= 0 {
		t = ts.last[i]
		ts.last = slices.Delete(ts.last, i, i+1)
	}
	ts.last = append(ts.last, t)
	if len(ts.last) > mostTapes {
		ts.last = slices.Delete(ts.last, 0, len(ts.last)-mostTapes)
	}
	return t
}

func (ts *tapes) find(id string) *Tape {
	if ts == nil {
		return nil
	}
	ts.mu.Lock()
	defer ts.mu.Unlock()
	if i := slices.IndexFunc(ts.last, func(t *Tape) bool { return t.id == id }); i >= 0 {
		return ts.last[i]
	}
	return nil
}
