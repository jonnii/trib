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

// pageCache shares repository reads across viewers of one branch. Use the
// server context for these reads so a client leaving can't cancel them.
type pageCache struct {
	trib   *engine.Trib
	branch string

	mu    sync.Mutex
	last  time.Time
	reply pageStatus
	// Charts change when a commit lands or an event arrives.
	head   string
	event  int64
	charts []byte
}

func (c *pageCache) events() []engine.Event {
	events, err := c.trib.Events(c.branch)
	if err != nil {
		return nil // the status has the problem too
	}
	return events
}

// current returns a copy so callers can add page and promotion details.
// The snapshot and batch checks themselves are read-only.
func (c *pageCache) current(ctx context.Context, maxAge time.Duration) pageStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refresh(ctx, maxAge)
	return c.reply
}

// refresh runs under mu. Keep the last good snapshot on failure and
// throttle retries just like successful reads.
func (c *pageCache) refresh(ctx context.Context, maxAge time.Duration) {
	if time.Since(c.last) < maxAge {
		return
	}
	s, err := c.trib.Status(ctx, c.branch)
	if err != nil {
		c.reply.Problem = err.Error()
	} else {
		c.reply = pageStatus{Snapshot: s, BatchChecks: batchChecks(s.Queue, c.events)}
	}
	c.last = time.Now()
}

func (c *pageCache) history(ctx context.Context) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refresh(ctx, refreshEvery)
	if c.reply.Snapshot == nil || len(c.reply.Commits) == 0 {
		return nil, errors.New("there is no history yet")
	}
	head := c.reply.Commits[0].SHA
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
