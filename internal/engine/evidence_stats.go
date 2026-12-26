package engine

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
)

// EvidenceStats counts one decision per check in a completed batch. Tip coverage
// counts each submission separately, even when several landed together.
type EvidenceStats struct {
	// The page estimates savings for the checks still in use, starting
	// with the first observed duration of each. The breakdown includes
	// retired checks too, under the definitions used at each landing.
	SavedSeconds float64                    `json:"saved_seconds"`
	RanSeconds   float64                    `json:"ran_seconds"`
	Runs         int                        `json:"runs"`
	Unchecked    int                        `json:"unchecked"`
	MissingOnly  int                        `json:"missing_only"`
	From         time.Time                  `json:"from"`
	To           time.Time                  `json:"to"`
	Checks       map[string]*EvidenceCounts `json:"checks"`
	Agents       map[string]*TipCoverage    `json:"agents"`
	Files        map[string]int             `json:"files"`
}

type TipCoverage struct {
	Tips   int `json:"tips"`
	Checks int `json:"checks"`
	Proven int `json:"proven"`
}

// EvidenceCounts separates recorded passes at landing by why the inputs
// needed checking. Main and Batch describe differences, not their cause.
type EvidenceCounts struct {
	Reused         int     `json:"reused"`
	Missing        int     `json:"missing"`
	Main           int     `json:"main"`
	Batch          int     `json:"batch"`
	Elsewhere      int     `json:"elsewhere"` // it had only passed on another platform
	Other          int     `json:"other"`
	Seconds        float64 `json:"seconds"`
	MissingSeconds float64 `json:"missing_seconds"`
	// ElsewhereSeconds is what the check would have saved if it said that any platform will do.
	ElsewhereSeconds float64 `json:"elsewhere_seconds"`
	WithoutSeconds   float64 `json:"without_seconds"`

	Shadow map[string]*PredictionCounts `json:"shadow,omitempty"`

	times       []time.Duration
	reusedSince int
}

type EvidenceOptions struct {
	Runs    int
	From    time.Time
	Without []string
}

// evidenceMerge is one first-parent merge. Its second parent is the submitted
// tip. Only the newest merge of a batch carries the batch's passes.
type evidenceMerge struct {
	Landing
	agent   string
	message string
}

func (t *Reader) EvidenceStats(ctx context.Context, branch string, opts EvidenceOptions) (*EvidenceStats, error) {
	if opts.Runs < 1 {
		return nil, fmt.Errorf("-n has to be at least 1")
	}
	for _, pattern := range opts.Without {
		if _, err := path.Match(pattern, ""); err != nil {
			return nil, fmt.Errorf("-without %q: %w", pattern, err)
		}
	}
	ref, _, err := t.sync(ctx, branch)
	if err != nil {
		return nil, err
	}
	head, err := t.repo.commit(ref)
	if err != nil {
		return nil, err
	}
	stats := &EvidenceStats{Checks: map[string]*EvidenceCounts{}, Agents: map[string]*TipCoverage{}, Files: map[string]int{}}
	var batch []evidenceMerge
	// Read in pages so -n counts complete runs, even across a page boundary.
	const page = 128
pages:
	for offset := 0; stats.Runs < opts.Runs; offset += page {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		out, err := t.repo.git("log", "--first-parent", "--grep=^"+landedTrailer+": ",
			fmt.Sprint("--skip=", offset), fmt.Sprint("--max-count=", page), "-z",
			"--format=%H%n%P%n%cI%n"+trailers(landedTrailer)+"%n%b", head, "--")
		if err != nil {
			return nil, err
		}
		entries := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
		for _, entry := range entries {
			f := strings.SplitN(entry, "\n", 5)
			if len(f) != 5 {
				continue
			}
			m := evidenceMerge{message: f[4], agent: "unknown"}
			m.Commit, m.Together = f[0], 1
			m.read(f[3])
			m.Time, _ = time.Parse(time.RFC3339, f[2])
			parents := strings.Fields(f[1])
			if m.Run == "" || len(parents) != 2 || parents[1] != string(m.Request) {
				batch = nil
				continue
			}
			if len(batch) > 0 && batch[0].Run != m.Run {
				batch = nil
			}
			if len(batch) == 0 && m.Time.Before(opts.From) {
				break pages
			}
			if makers := readMakers(said(m.message, agentTrailer), nil); len(makers.Agents) > 0 {
				m.agent = makers.Agents[0].Name
			}
			batch = append(batch, m)
			if len(batch) != batch[0].Together {
				continue
			}
			if err := t.measureEvidence(ctx, stats, batch, opts.Without); err != nil {
				return nil, fmt.Errorf("landing %s: %w", m.Run, err)
			}
			if stats.Runs == 0 {
				stats.To = batch[0].Time
			}
			stats.From = batch[0].Time
			stats.Runs++
			if stats.Runs == opts.Runs {
				break
			}
			batch = nil
		}
		if len(entries) < page {
			break
		}
	}
	if stats.Runs > 0 {
		config, err := t.repo.config(head)
		if err != nil {
			return nil, err
		}
		for _, name := range config.Stages[0].Checks {
			if c := stats.Checks[name]; c != nil {
				stats.SavedSeconds += median(c.times).Seconds() * float64(c.reusedSince)
				stats.RanSeconds += c.Seconds
			}
		}
	}
	return stats, nil
}

type tipEvidence struct {
	sha         string
	passed      passes
	predictions map[string]prediction
	tipPasses   []evidence
	coverage    *TipCoverage
	skipped     []string
}

// Use what was recorded in the tip's ancestry at submission, never the
// evidence added by the landing itself. These are observations, not passes
// to trust for a new landing.
func (t *Reader) measureEvidence(ctx context.Context, s *EvidenceStats, batch []evidenceMerge, without []string) error {
	last := batch[0]
	config, err := t.repo.config(last.Commit)
	if err != nil {
		return err
	}
	stage := config.Stages[0]
	var tips []tipEvidence
	for _, m := range batch {
		if err := ctx.Err(); err != nil {
			return err
		}
		sha := string(m.Request)
		past, err := t.repo.past(sha)
		if err != nil {
			return err
		}
		if len(past) == 0 {
			return fmt.Errorf("missing tip %s", sha)
		}
		if s.Agents[m.agent] == nil {
			s.Agents[m.agent] = &TipCoverage{}
		}
		tip := tipEvidence{sha: sha, passed: passes{}, coverage: s.Agents[m.agent], skipped: words(said(past[0].message, skipTrailer))}
		tip.predictions = readPredictions(past[0].message)
		tip.tipPasses = past[0].proofs
		tip.coverage.Tips++
		for _, commit := range past {
			for _, proof := range commit.proofs {
				tip.passed.add(proof, commit.sha)
			}
		}
		tips = append(tips, tip)
	}
	ran := map[string]evidence{}
	for _, proof := range parseTrailers(last.message) {
		ran[proof.check] = proof
	}
	skipped := words(said(last.message, skipTrailer))
	checked, missing := 0, 0
	for _, name := range stage.Checks {
		if slices.Contains(skipped, name) {
			continue
		}
		if s.Checks[name] == nil {
			s.Checks[name] = &EvidenceCounts{}
		}
		counts := s.Checks[name]
		c := plannedCheck{name: name, Check: config.Used(stage, name)}
		proof, again := ran[name]
		before := counts.Missing
		if err := t.measureCheck(ctx, s, counts, c, last.Commit, tips, proof, without); err != nil {
			return err
		}
		if again {
			checked++
		}
		missing += counts.Missing - before
	}
	switch checked {
	case 0:
		s.Unchecked++
	case missing:
		s.MissingOnly++
	}
	return nil
}

// Compare the inputs the landing would see on each tip. For the file
// ranking use one proven tip per check, preferring the smallest difference.
// A what-if may match any proven tip, but credit the worker time only once.
func (t *Reader) measureCheck(ctx context.Context, s *EvidenceStats, counts *EvidenceCounts, c plannedCheck, commit string, tips []tipEvidence, proof evidence, without []string) error {
	var landed input
	var err error
	if proof.key != "" || slices.ContainsFunc(tips, func(tip tipEvidence) bool {
		_, ok := tip.predictions[c.name]
		return ok
	}) {
		landed, err = t.input(c, commit)
		if err != nil {
			return err
		}
	}
	if proof.key != "" {
		counts.Seconds += proof.run.Seconds()
		if proof.run > 0 {
			counts.times = append(counts.times, proof.run)
			// We visit newest first. Don't credit runs before the earliest sample.
			counts.reusedSince = counts.Reused
		}
	}
	same, known, elsewhere, skipped := false, false, false, false
	var predictions []predictionSample
	var closest []string
	possible := false
	for _, tip := range tips {
		if err := ctx.Err(); err != nil {
			return err
		}
		in, err := t.input(c, tip.sha)
		if err != nil {
			return err
		}
		key := in.key(c)
		tip.coverage.Checks++
		if len(tip.passed[key]) > 0 {
			tip.coverage.Proven++
		}
		if p, ok := tip.predictions[c.name]; ok && p.Tip == key {
			for _, pass := range tip.tipPasses {
				if pass.check == c.name && pass.key == key {
					different := !c.Anywhere && pass.on != "" && proof.on != "" && pass.on != proof.on
					predictions = append(predictions, predictionSample{p, pass.run.Seconds(), different})
					break
				}
			}
		}
		if proof.key == "" {
			continue
		}
		known = known || len(tip.passed[proof.key]) > 0
		elsewhere = elsewhere || !c.Anywhere && tip.passed.elsewhere(proof)
		if key == proof.key {
			same = true
			skipped = skipped || slices.Contains(tip.skipped, c.name)
			continue
		}
		if len(tip.passed[key]) == 0 || landed.key(c) != proof.key {
			continue
		}
		out, err := t.repo.git("diff-tree", "-r", "--no-renames", "--name-only", "-z", in.tree, landed.tree, "--")
		if err != nil {
			return err
		}
		files := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
		if closest == nil || len(files) < len(closest) {
			closest = files
		}
		possible = possible || allWithout(files, without)
	}
	if len(predictions) > 0 {
		actual := proof.key
		if actual == "" {
			actual = landed.key(c)
		}
		counts.score(predictions, actual, !known && !skipped && proof.key == landed.key(c), proof.run.Seconds())
	}
	switch {
	case proof.key == "":
		counts.Reused++
	case elsewhere:
		counts.Elsewhere++
		counts.ElsewhereSeconds += proof.run.Seconds()
	case known || skipped || landed.key(c) != proof.key:
		counts.Other++
	case same:
		counts.Missing++
		counts.MissingSeconds += proof.run.Seconds()
	default:
		if len(tips) > 1 {
			counts.Batch++
		} else {
			counts.Main++
		}
		for _, file := range closest {
			s.Files[file]++
		}
		if possible {
			counts.WithoutSeconds += proof.run.Seconds()
		}
	}
	return nil
}

func allWithout(files, patterns []string) bool {
	for _, file := range files {
		if !slices.ContainsFunc(patterns, func(pattern string) bool {
			ok, _ := path.Match(pattern, file)
			return ok
		}) {
			return false
		}
	}
	return len(files) > 0
}

// PredictionCounts compares a single policy with completed landings.
// Each changed prediction would cost a check on the submitting machine.
// Several predictions can match the same landing, which only runs once.
type PredictionCounts struct {
	Samples       int     `json:"samples"`
	Changed       int     `json:"changed"`
	Matches       int     `json:"matches"`
	Covered       int     `json:"covered"`
	AgentSeconds  float64 `json:"agent_seconds"`
	MissedSeconds float64 `json:"missed_seconds"`
	WorkerSeconds float64 `json:"worker_seconds"`
}

type predictionSample struct {
	prediction
	seconds           float64
	differentPlatform bool
}

func (c *EvidenceCounts) score(samples []predictionSample, actual EvidenceKey, reran bool, seconds float64) {
	if c.Shadow == nil {
		c.Shadow = map[string]*PredictionCounts{"latest": {}, "queue": {}, "queue<4": {}}
	}
	for policy, counts := range c.Shadow {
		covered := false
		for _, p := range samples {
			counts.Samples++
			key := p.Queue
			switch policy {
			case "latest":
				key = p.Latest
			case "queue<4":
				if p.Ahead >= 4 {
					continue
				}
			}
			if key == p.Tip {
				continue
			}
			counts.Changed++
			counts.AgentSeconds += p.seconds
			if key != actual {
				counts.MissedSeconds += p.seconds
				continue
			}
			counts.Matches++
			if reran && !p.differentPlatform && !covered {
				counts.Covered++
				counts.WorkerSeconds += seconds
				covered = true
			}
		}
	}
}
