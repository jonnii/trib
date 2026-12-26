package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

func evidenceCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	ref := flags.String("ref", "main", "")
	stats := flags.Bool("stats", false, "")
	asJSON := flags.Bool("json", false, "")
	since := flags.Duration("since", 0, "")
	options := engine.EvidenceOptions{}
	flags.IntVar(&options.Runs, "n", 100, "")
	flags.Func("without", "", func(pattern string) error { options.Without = append(options.Without, pattern); return nil })
	inToto := flags.Bool("in-toto", false, "")
	local := flags.Bool("local", false, "")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *stats {
		if *inToto || flags.NArg() != 0 {
			return errors.New("use -stats without -in-toto or a commit")
		}
		if *since < 0 {
			return errors.New("-since can't be less than zero")
		}
		if *since > 0 {
			options.From = time.Now().Add(-*since)
		}
	} else {
		var needsStats string
		flags.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "json", "n", "since", "without":
				needsStats = f.Name
			}
		})
		if needsStats != "" {
			return fmt.Errorf("-%s needs -stats", needsStats)
		}
	}
	if flags.NArg() > 1 {
		return errors.New("usage: trib evidence [-ref main] [-in-toto] [commit]")
	}
	commit := "HEAD"
	if flags.NArg() == 1 {
		commit = flags.Arg(0)
	}
	t, err := engine.Open(".", os.Stdout, engine.Options{Jobs: runtime.NumCPU(), Local: *local})
	if err != nil {
		return err
	}
	if *stats {
		s, err := t.EvidenceStats(ctx, *ref, options)
		if err != nil {
			return err
		}
		if *asJSON {
			return writeJSON(os.Stdout, s)
		}
		return writeEvidenceStats(os.Stdout, s, *ref, options.Without)
	}
	p, err := t.Prove(ctx, *ref, commit)
	if err != nil {
		return err
	}
	if *inToto {
		return writeStatements(os.Stdout, os.Stderr, p)
	}
	return writeEvidence(os.Stdout, p)
}

func writeEvidence(out io.Writer, p *engine.Proven) error {
	w := bufio.NewWriter(out)
	fmt.Fprintf(w, "%s %s\n", short(p.Commit), p.Title)
	stage, width := "", 0
	for _, c := range p.Checks {
		width = max(width, len(c.Check))
	}
	for _, c := range p.Checks {
		if c.Stage != stage {
			stage = c.Stage
			fmt.Fprintf(w, "\n%s\n", stage)
		}
		fmt.Fprintf(w, "  %-*s  %s\n", width, c.Check, proven(c, p.Commit))
	}
	return w.Flush()
}

func proven(c engine.ProvenCheck, commit string) string {
	said := map[engine.ProofKind]string{
		engine.ProofCommit: "passed in trib commit",
		engine.ProofLand:   "passed before landing",
		engine.ProofRun:    "passed afterwards",
	}[c.By]
	if said == "" {
		return "nothing says that it passed"
	}
	if c.In != commit {
		said += ", as " + short(c.In) + " says"
	}
	if c.On != "" {
		said += ", on " + string(c.On)
	}
	if c.Failed > 0 {
		said += fmt.Sprintf(", after failing %d times on the same files", c.Failed)
	}
	return said
}

// The formats are at https://github.com/in-toto/attestation, under spec/v1/statement.md and
// spec/predicates/test-result.md.
const (
	statementType  = "https://in-toto.io/Statement/v1"
	testResultType = "https://in-toto.io/attestation/test-result/v0.1"
)

type statement struct {
	Type          string     `json:"_type"`
	Subject       []resource `json:"subject"`
	PredicateType string     `json:"predicateType"`
	Predicate     testResult `json:"predicate"`
}

type testResult struct {
	Result        string     `json:"result"`
	Configuration []resource `json:"configuration"`
	PassedTests   []string   `json:"passedTests"`
}

type resource struct {
	Name        string            `json:"name,omitempty"`
	Digest      map[string]string `json:"digest"`
	Annotations *checkNotes       `json:"annotations,omitempty"`
}

// checkNotes has what the format has no field for.
type checkNotes struct {
	Stage   string `json:"stage"`
	Check   string `json:"check"`
	Command string `json:"command"`
	Key     string `json:"evidenceKey"`
	By      string `json:"passedIn"` // commit, land or run
	Commit  string `json:"recordedIn"`
	Time    string `json:"time,omitempty"`
	Failed  int    `json:"failedBefore,omitempty"`
	On      string `json:"platform,omitempty"`
}

// writeStatements writes one statement per line. There is none for a check that nothing says
// passed, since that isn't a failure either, so it names those on the side.
func writeStatements(out, aside io.Writer, p *engine.Proven) error {
	encoder := json.NewEncoder(out)
	encoder.SetEscapeHTML(false)
	var missing []string
	for _, c := range p.Checks {
		if c.By == engine.ProofNone {
			missing = append(missing, c.Stage+"/"+c.Check)
			continue
		}
		notes := &checkNotes{Stage: c.Stage, Check: c.Check, Command: c.Command, Key: string(c.Key), By: string(c.By), Commit: c.In, Failed: c.Failed, On: string(c.On)}
		if !c.Time.IsZero() {
			notes.Time = c.Time.UTC().Format(time.RFC3339)
		}
		if err := encoder.Encode(statement{
			Type:          statementType,
			Subject:       []resource{{Digest: map[string]string{"gitCommit": p.Commit}}},
			PredicateType: testResultType,
			Predicate: testResult{
				Result:        "PASSED",
				Configuration: []resource{{Name: "trib.yaml", Digest: map[string]string{"gitBlob": p.Config}, Annotations: notes}},
				PassedTests:   []string{c.Check},
			},
		}); err != nil {
			return err
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		fmt.Fprintf(aside, "nothing says that these passed on %s, so they are left out: %s\n", short(p.Commit), strings.Join(missing, ", "))
	}
	return nil
}
