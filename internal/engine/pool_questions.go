package engine

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	cfg "github.com/jonnii/trib/internal/config"
)

// AnswerPath and a question's id is where a worker answers it.
const AnswerPath = "/work/answer/"

const (
	mergeProgram = "trib-merge-"
	// mostAnswer is the size of the largest answer.
	mostAnswer = 64 << 20
)

// SentQuestion is for a merge tool on a worker, which is part of what a project needs to
// build and so isn't on the watcher. It takes a moment, and so no room from checks.
type SentQuestion struct {
	Merge string          `json:"merge"` // the tool's name in trib.yaml
	Input json.RawMessage `json:"input"`
}

// WorkerAnswer is what the tool printed, or why it couldn't be asked.
type WorkerAnswer struct {
	Output []byte `json:"output,omitempty"`
	Error  string `json:"error,omitempty"`
}

// enquiry is a question that somebody waits for.
type enquiry struct {
	SentQuestion
	worker string // that has it
	ended  chan WorkerAnswer
}

// ask has a worker run a merge tool. It gives up after limit, including the time until
// there is a worker.
func (p *Pool) ask(ctx context.Context, limit time.Duration, tool string, input []byte) ([]byte, error) {
	id, q := attemptID(rand.Text()), &enquiry{SentQuestion: SentQuestion{tool, input}, ended: make(chan WorkerAnswer, 1)}
	p.mu.Lock()
	var best *poolWorker
	able, others := false, false
	for _, w := range p.workers {
		if !p.open(w) {
			continue
		}
		if !w.merges(tool) {
			others = true
			continue
		}
		able = true
		if w.asks != nil && (best == nil || w.busy < best.busy) {
			best = w
		}
	}
	if others && !able {
		p.mu.Unlock()
		return nil, fmt.Errorf("no worker has %s%s", mergeProgram, tool)
	}
	p.questions[id] = q
	if best != nil {
		p.enquire(id, q, best)
	}
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		delete(p.questions, id)
	}()
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	select {
	case a := <-q.ended:
		if a.Error != "" {
			return nil, fmt.Errorf("on worker %s: %s", q.worker, a.Error)
		}
		return a.Output, nil
	case <-ctx.Done():
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case !errors.Is(ctx.Err(), context.DeadlineExceeded):
		return nil, ctx.Err()
	case q.worker == "":
		return nil, fmt.Errorf("no worker with %s%s came within %s", mergeProgram, tool, limit)
	}
	return nil, fmt.Errorf("worker %s didn't answer within %s", q.worker, limit)
}

// enquire gives a question to a worker that waits for something to do. The caller holds the
// pool lock.
func (p *Pool) enquire(id attemptID, q *enquiry, w *poolWorker) {
	q.worker = w.Name
	w.asks <- id
	w.asks = nil
}

// question finds one for a worker, whether or not that has room for checks. The caller holds
// the pool lock.
func (p *Pool) question(w *poolWorker) (found bool) {
	for id, q := range p.questions {
		if q.worker == "" && !w.closing && w.merges(q.Merge) {
			p.enquire(id, q, w)
			return true
		}
	}
	return false
}

// answer hears what a worker says to a question.
func (p *Pool) answer(w http.ResponseWriter, r *http.Request, id attemptID) {
	var a WorkerAnswer
	if err := json.NewDecoder(io.LimitReader(r.Body, mostAnswer)).Decode(&a); err != nil {
		a = WorkerAnswer{Error: "its answer didn't arrive: " + err.Error()}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	q := p.questions[id]
	if q == nil {
		http.Error(w, "nobody waits for that", http.StatusGone)
		return
	}
	delete(p.questions, id)
	q.ended <- a
}

func (o Offer) merges(tool string) bool { return slices.Contains(o.Merge, tool) }

// mergeTools returns the names of the merge tools that this machine has.
func mergeTools() (names []string) {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		entries, _ := os.ReadDir(cmp.Or(dir, "."))
		for _, e := range entries {
			if name, ok := strings.CutPrefix(e.Name(), mergeProgram); ok && cfg.ValidName(name) {
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// reply asks this machine's merge tool. Like any adapter that runs as whoever runs trib, so
// that checks can't get at what it answers.
func (w *workshop) reply(ctx context.Context, sent *SentJob) {
	var a WorkerAnswer
	if tool := sent.Question.Merge; !cfg.ValidName(tool) {
		a.Error = fmt.Sprintf("%q can't be the name of a merge tool", tool)
	} else if said, err := w.repo.runAdapter(ctx, adapterTimeout, mergeProgram+tool, sent.Question.Input, adapterEnv()); err != nil {
		a.Error = err.Error()
	} else {
		a.Output = said
	}
	body, err := json.Marshal(a)
	if err != nil {
		return // it is only text and bytes
	}
	// It still says so if the worker is told to stop.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), adapterTimeout)
	defer cancel()
	res, err := w.post(ctx, AnswerPath+sent.ID, strings.NewReader(string(body)))
	if err != nil {
		w.logger.Warn("Can't answer", "event", "worker.answer.error", "worker", w.offer.Name, "error", err,
			linef("trib: can't say what %s%s answered: %v", mergeProgram, sent.Question.Merge, err))
		return
	}
	res.Body.Close()
}
