package engine

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A prediction names inputs only. It must never appear among passing evidence.
const shadowTrailer = "Trib-Shadow"

type prediction struct {
	Tip, Latest, Queue EvidenceKey
	Ahead              int // queued changes to this check's inputs
}

// predict uses the same fetched requests as the conflict warning. Try the
// staged commit last, first on the target alone, then after each request.
// Use only Git's clean merges, without asking a settler to resolve conflicts.
func (t *Trib) predict(ctx context.Context, s *staged, target string, q *Queue, head, branch string) map[string]prediction {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	merge := func(base, work string) string {
		tree, err := t.repo.commands().Run(ctx, "merge-tree", "--write-tree", "--no-messages", base, work)
		if err != nil || !isID(tree) {
			return ""
		}
		return tree
	}
	out := map[string]prediction{}
	for _, name := range s.stage.Checks {
		out[name] = prediction{}
	}
	record := func(tree string, queued bool) bool {
		if tree == "" || ctx.Err() != nil {
			return false
		}
		config, err := t.repo.config(tree)
		if err != nil {
			return false
		}
		stage := config.Stages[0]
		for name, p := range out {
			if ctx.Err() != nil {
				return false
			}
			c := plannedCheck{name: name, Check: s.config.Used(s.stage, name)}
			if !slices.Contains(stage.Checks, name) || !c.Equal(config.Used(stage, name)) {
				delete(out, name)
				continue
			}
			in, err := t.input(c, tree)
			if err != nil {
				return false
			}
			key := in.key(c)
			if !queued {
				tip, err := t.input(c, s.tree)
				if err != nil {
					return false
				}
				p.Tip, p.Latest = tip.key(c), key
			} else if p.Queue != key {
				p.Ahead++
			}
			p.Queue = key
			out[name] = p
		}
		return ctx.Err() == nil
	}
	if !record(merge(target, head), false) {
		return nil
	}
	base := target
	for _, r := range q.Requests {
		if r.Branch == branch || isHotfixBranch(r.Branch) || (r.State != QueueStateWaiting && r.State != QueueStateChecking) {
			continue
		}
		tree := merge(base, r.SHA)
		if tree == "" {
			return nil
		}
		next, err := t.repo.commitTree(ctx, "trib: predicted landing\n", tree, base, r.SHA)
		if err != nil || !record(merge(next, head), true) {
			return nil
		}
		base = next
	}
	return out
}

// Preserve the original snapshot across -wait, even if main has moved by
// the time the commit resumes. Missing diagnostics never block a commit.
type predictionLog struct {
	ID, Target string
	Checks     map[string]prediction
}

func (s steps) savePredictions(id, target string, checks map[string]prediction) {
	data, err := json.Marshal(predictionLog{id, target, checks})
	if err == nil {
		_ = os.WriteFile(s.log+".shadow", data, 0o600)
	}
}

func (s steps) loadPredictions(id, target string) map[string]prediction {
	data, err := os.ReadFile(s.log + ".shadow")
	var log predictionLog
	if err != nil || json.Unmarshal(data, &log) != nil || log.ID != id || log.Target != target {
		return nil
	}
	return log.Checks
}

func (p prediction) valid() bool {
	for _, key := range []EvidenceKey{p.Tip, p.Latest, p.Queue} {
		if len(key) != 32 {
			return false
		}
		if _, err := hex.DecodeString(string(key)); err != nil {
			return false
		}
	}
	return p.Ahead >= 0 && (p.Ahead > 0 || p.Latest == p.Queue)
}

// Only sample checks with a pass on the staged inputs in this commit.
// The tip key lets the reader discard stale observations after a rebase.
func appendPredictions(trailers []string, checks map[string]prediction) []string {
	if len(checks) == 0 {
		return trailers
	}
	for _, proof := range parseTrailers(strings.Join(trailers, "\n")) {
		p, ok := checks[proof.check]
		if ok && p.valid() && proof.key == p.Tip {
			trailers = append(trailers, fmt.Sprintf("%s: %s %s %s %s %d", shadowTrailer, proof.check, p.Tip, p.Latest, p.Queue, p.Ahead))
		}
	}
	return trailers
}

func readPredictions(message string) map[string]prediction {
	var checks map[string]prediction
	for _, line := range said(message, shadowTrailer) {
		f := strings.Fields(line)
		if len(f) != 5 {
			continue
		}
		n, err := strconv.Atoi(f[4])
		p := prediction{EvidenceKey(f[1]), EvidenceKey(f[2]), EvidenceKey(f[3]), n}
		if err == nil && p.valid() {
			if checks == nil {
				checks = map[string]prediction{}
			}
			checks[f[0]] = p
		}
	}
	return checks
}
