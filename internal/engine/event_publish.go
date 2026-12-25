package engine

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/jonnii/trib/internal/git"
	"github.com/jonnii/trib/internal/protocol"
)

// A publication updates the log, its reports and any accompanying refs in
// one atomic push. Only apply it locally once we know the push succeeded.
type publication struct {
	tx    git.Transaction
	tip   string
	batch []Event
	now   state
}

// sentEvents is a push that failed. If only the reply was lost, its events are there all the same.
type sentEvents struct {
	old, tip string
	once     []int64
}

const maxEventRetries = 5

// add writes events down after all that others wrote, and shares the reports that they
// change.
func (l *eventLog) add(ctx context.Context, events []Event, with git.Transaction) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	reports := map[string]string{} // the commit that holds each one, by ref
	for try := 0; ; try++ {
		if err := l.catchUp(); err != nil {
			return err
		}
		l.settleAttempts()
		mine, err := l.allowed(events)
		if err != nil {
			return err
		}
		mine = slices.DeleteFunc(slices.Clone(mine), func(e Event) bool { return l.written[e.once] })
		p, err := l.preparePublication(ctx, mine, with, reports)
		if err != nil {
			return err
		}
		if len(p.tx) == 0 {
			l.written = nil
			return l.remember(events)
		}
		if pushErr := l.pushPublication(ctx, p.tx, len(with) > 0); pushErr != nil {
			l.attempted(p.tip, mine)
			retry, err := l.recoverPublication(ctx, p.tip, try, pushErr)
			if err != nil {
				return err
			}
			if retry {
				continue
			}
		}
		if err := l.applyPublication(p); err != nil {
			return err
		}
		l.written = nil
		return l.remember(events)
	}
}

// attempted notes a push that said it failed. It needs mu.
func (l *eventLog) attempted(tip string, events []Event) {
	if tip == l.tip {
		return
	}
	a := sentEvents{old: l.tip, tip: tip}
	for _, e := range events {
		if e.once != 0 {
			a.once = append(a.once, e.once)
		}
	}
	l.unsure = append(l.unsure, a)
}

// settleAttempts finds out which of those got there after all, once the log has moved on.
// Until then they still can. What they brought stays in written until nobody has it to
// write down any more. It needs mu.
func (l *eventLog) settleAttempts() {
	l.unsure = slices.DeleteFunc(l.unsure, func(a sentEvents) bool {
		if l.tip == a.old || l.tip == "" {
			return false
		}
		if there, err := l.repo.contains(l.tip, a.tip); err == nil && there {
			if l.written == nil {
				l.written = map[int64]bool{}
			}
			for _, id := range a.once {
				l.written[id] = true
			}
		}
		return true
	})
}

// A competing writer changes the log parent and event numbers. The report
// commits describe the same final values and can be reused across attempts.
func (l *eventLog) preparePublication(ctx context.Context, events []Event, with git.Transaction, reports map[string]string) (*publication, error) {
	batch, now, err := l.batch(events)
	if err != nil {
		return nil, err
	}
	pack := reportBatch{repo: l.repo}
	tx := slices.Clone(with)
	tip := l.tip
	if len(batch) > 0 {
		before := []string{tip}
		if l.since+len(batch) > 2*keepEvents {
			batch, before = l.shorten(batch, now), nil
		} else if tip == "" {
			before = nil
		}
		data, err := json.Marshal(batch)
		if err != nil {
			return nil, err
		}
		tip = pack.commit(progressSubject, string(data), before...)
		// It only gets there if nobody else wrote something in the meantime.
		tx = append(tx, git.RefUpdate{Ref: git.Ref(l.ref), Old: l.tip, New: tip})
	}
	changed := map[string]bool{}
	for _, e := range batch {
		for name := range e.Changes {
			changed[name] = true
		}
	}
	for _, e := range events {
		// Check ownership again after every competing push.
		if e.claims != "" && e.now != nil && !l.takenOver(e.claims) {
			ref := protocol.Root + e.claims
			if reports[ref] == "" {
				reports[ref] = pack.commit(progressSubject, string(e.now))
			}
			tx = append(tx, git.RefUpdate{Mode: git.Force, Ref: git.Ref(ref), New: reports[ref]})
		}
		if e.about == "" || l.writer != nil && !changed[e.about] {
			continue // or the ref says that already, and a newer one may have changed it since
		}
		ref := protocol.Root + e.about
		if reports[ref] == "" {
			data, err := json.Marshal(now[e.about])
			if err != nil {
				return nil, err
			}
			reports[ref] = pack.commit(progressSubject, string(data))
		}
		tx = append(tx, git.RefUpdate{Mode: git.Force, Ref: git.Ref(ref), New: reports[ref]})
	}
	if err := pack.store(ctx); err != nil {
		return nil, err
	}
	return &publication{tx: tx, tip: tip, batch: batch, now: now}, nil
}

func (l *eventLog) pushPublication(ctx context.Context, tx git.Transaction, lockRefs bool) error {
	if lockRefs {
		// Git also updates remote-tracking branches. Release the lock before
		// recovery, since fetching the log takes the same lock.
		defer l.repo.lockRefs()()
	}
	return l.repo.commands().Push(ctx, remoteName, tx)
}

func (l *eventLog) recoverPublication(ctx context.Context, tip string, try int, pushErr error) (retry bool, err error) {
	if err := l.repo.fetchEvents(ctx, l.ref); err != nil {
		return false, pushErr
	}
	remote, err := l.repo.ref(l.ref)
	if err != nil {
		return false, err
	}
	return publicationResult(l.tip, tip, remote, try, pushErr)
}

// An unchanged log cannot confirm a push, even if we only sent reports.
func publicationResult(old, tip, remote string, try int, pushErr error) (retry bool, err error) {
	switch {
	case remote == old:
		return false, pushErr
	case remote == tip:
		return false, nil // Only the reply was lost.
	case try >= maxEventRetries:
		return false, pushErr
	default:
		return true, nil // Another writer advanced the log.
	}
}

func (l *eventLog) applyPublication(p *publication) error {
	batch := p.batch
	// The next fetch would do this too, but this way it has nothing to bring.
	if err := l.repo.updateRefs(localMirrors(p.tx).UpdateRefInput()); err != nil {
		return err
	}
	if len(batch) > 0 {
		if first := batch[0].N; first <= l.last {
			l.events, l.since = nil, 0 // the batch has them again
		}
		for _, e := range batch {
			l.hear(e)
			l.known.take(e)
			if e.Kind != Noted {
				l.events = append(l.events, e.plain())
			}
		}
		l.tip, l.last = p.tip, batch[len(batch)-1].N
		l.since += len(batch)
	}
	l.state = p.now
	return nil
}
