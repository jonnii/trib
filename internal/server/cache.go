package server

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

type pageStatus struct {
	*engine.Snapshot
	BatchChecks map[string][]engine.CheckStatus `json:"batchChecks,omitempty"`
	Problem     string                          `json:"problem,omitempty"` // why the snapshot is old or missing
	Page        string                          `json:"page"`              // version for open tabs to compare with their own
	Hosted      bool                            `json:"hosted,omitempty"`
	// Promotes says that trib watch asks this page what to promote. Asked
	// lists decisions the watcher hasn't reported on yet.
	Promotes bool              `json:"promotes,omitempty"`
	Asked    []engine.StageAsk `json:"asked,omitempty"`
	// Mutes and Muting are the same about tests.
	Mutes  bool             `json:"mutes,omitempty"`
	Muting []engine.MuteAsk `json:"muting,omitempty"`
}

// answerWithin is how old a status people get at once, while the page looks for news. Longer ago
// than this, nobody was looking, and they wait instead of seeing what was true some time ago.
const answerWithin = time.Minute

// pageCache shares repository reads across viewers of one branch. Use the
// server context for these reads so a client leaving can't cancel them.
type pageCache struct {
	trib   *engine.Trib
	branch string

	reading sync.Mutex // held while asking the remote, which can take seconds
	mu      sync.Mutex // guards what follows, and is never held for long
	last    time.Time
	reply   pageStatus

	// Charts change when a commit lands or an event arrives.
	drawing sync.Mutex
	head    string
	event   int64
	charts  []byte

	preparing sync.Mutex
	prepared  string // what the last preparation was about
}

func (c *pageCache) events() []engine.Event {
	events, err := c.trib.Events(c.branch)
	if err != nil {
		return nil // the status has the problem too
	}
	return events
}

// current returns a copy so callers can add page and promotion details. It asks the remote
// first if what it knows is older than maxAge.
// The snapshot and batch checks themselves are read-only.
func (c *pageCache) current(ctx context.Context, maxAge time.Duration) pageStatus {
	if reply, age := c.known(); age < maxAge {
		return reply
	}
	c.reading.Lock()
	defer c.reading.Unlock()
	reply, age := c.known()
	if age < maxAge { // somebody else asked meanwhile
		return reply
	}
	return c.refresh(ctx)
}

// soon returns what is known right away and looks for news behind that, so that nobody waits
// for the remote. Pages hear of the news by themselves.
func (c *pageCache) soon(ctx context.Context) pageStatus {
	reply, age := c.known()
	if reply.Snapshot == nil || age >= answerWithin {
		return c.current(ctx, refreshEvery)
	}
	if age >= refreshEvery && c.reading.TryLock() {
		go func() {
			defer c.reading.Unlock()
			if _, age := c.known(); age >= refreshEvery {
				c.refresh(ctx)
			}
		}()
	}
	return reply
}

func (c *pageCache) known() (pageStatus, time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reply, time.Since(c.last)
}

// refresh runs under reading. Keep the last good snapshot on failure and
// throttle retries just like successful reads.
func (c *pageCache) refresh(ctx context.Context) pageStatus {
	s, err := c.trib.Status(ctx, c.branch)
	var checks map[string][]engine.CheckStatus
	if err == nil {
		checks = batchChecks(s.Queue, c.events)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err != nil {
		c.reply.Problem = err.Error()
	} else {
		c.reply = pageStatus{Snapshot: s, BatchChecks: checks}
	}
	c.last = time.Now()
	return c.reply
}

// prepare works out what people are likely to open next: the review of what can be promoted, and
// the charts. Both start git many times for each new commit. What it said is remembered, so
// this doesn't have to keep the answers. It returns at once.
func (c *pageCache) prepare(ctx context.Context) {
	reply, _ := c.known()
	if reply.Snapshot == nil || len(reply.Commits) == 0 || !c.preparing.TryLock() {
		return
	}
	about, stages := reply.Commits[0].SHA, []string{}
	for _, s := range reply.Stages {
		if e := s.Environment; e != nil && e.Ready != "" {
			stages = append(stages, s.Name)
			about += " " + s.Name + " " + e.Running + " " + e.Ready
		}
	}
	if about == c.prepared {
		c.preparing.Unlock()
		return
	}
	c.prepared = about
	go func() {
		defer c.preparing.Unlock()
		for _, stage := range stages {
			if ctx.Err() != nil {
				return
			}
			// Whoever asks for it gets the error too.
			_, _ = c.trib.Manifest(c.trib.Here(c.branch), stage, "")
		}
		_, _ = c.history(ctx)
	}()
}

func (c *pageCache) history(ctx context.Context) ([]byte, error) {
	reply := c.soon(ctx)
	c.drawing.Lock()
	defer c.drawing.Unlock()
	if reply.Snapshot == nil || len(reply.Commits) == 0 {
		return nil, errors.New("there is no history yet")
	}
	head := reply.Commits[0].SHA
	var event int64
	if all := c.events(); len(all) > 0 {
		event = all[len(all)-1].N
	}
	if head != c.head || event != c.event {
		h, err := c.trib.History(c.branch, head)
		if err != nil {
			return nil, err
		}
		data, err := json.Marshal(h)
		if err != nil {
			return nil, err
		}
		c.head, c.event, c.charts = head, event, data
	}
	return c.charts, nil
}
