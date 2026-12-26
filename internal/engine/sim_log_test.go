package engine

import (
	"bytes"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The clones in a simulation have complete histories and the same Git
// configuration. They can share Git's output for work and recent history
// by commit ID, provided this clone has received the commits too.
func (p *party) history(cmd *exec.Cmd) error {
	args := cmd.Args[1:]
	out, ok := cmd.Stdout.(*bytes.Buffer)
	if !ok || cmd.Dir != p.repo.Dir {
		return p.invoke(cmd)
	}
	key, ids := p.historyKey(args)
	if key == "" {
		return p.invoke(cmd)
	}
	p.mu.Lock()
	result, hit := p.histories[key]
	p.mu.Unlock()
	if hit {
		for _, id := range ids {
			if kind, _, found := p.repo.object(id); !found || kind != "commit" {
				return p.invoke(cmd)
			}
		}
		out.WriteString(result)
		return nil
	}
	if err := p.invoke(cmd); err != nil {
		return err
	}
	// A named ref may have moved while Git was running.
	if now, _ := p.historyKey(args); now == key {
		p.mu.Lock()
		defer p.mu.Unlock()
		if size := len(key) + out.Len(); p.historyBytes+size <= maxAnswers {
			if p.histories == nil {
				p.histories = make(map[string]string)
			}
			p.histories[key] = out.String()
			p.historyBytes += size
		}
	}
	return nil
}

func (p *party) historyKey(args []string) (string, []string) {
	var revisions []string
	switch {
	case len(args) == 4 && slices.Equal(args, recent(args[3])):
		revisions = args[3:]
	case len(args) >= 6 && args[1] == "--topo-order" && args[2] == "--boundary" && strings.HasPrefix(args[3], "--format=%m%x00%H%x00%P%x00%T%x00%aI%x00"):
		revisions = args[4:]
	default:
		return "", nil
	}
	var key strings.Builder
	key.WriteString(strings.Join(args[:len(args)-len(revisions)], "\x00"))
	var ids []string
	for _, rev := range revisions {
		key.WriteByte(0)
		id, exclude := strings.CutPrefix(rev, "^")
		if exclude {
			key.WriteByte('^')
		}
		if id == "HEAD" || strings.HasPrefix(id, "refs/") {
			_, id = p.repo.resolve(id)
		}
		if !isID(id) {
			return "", nil
		}
		key.WriteString(id)
		ids = append(ids, id)
	}
	return key.String(), ids
}

func TestSimulationSharedHistory(t *testing.T) {
	a, b, p := simulationClones(t)
	peer := &party{world: p.world, repo: a.repo}
	read := func(who *party, rev string) (string, error) {
		cmd := exec.Command("git", recent(rev)...)
		cmd.Dir = who.repo.Dir
		var buf bytes.Buffer
		cmd.Stdout = &buf
		err := who.start(cmd)
		return buf.String(), err
	}
	tip := a.more("local")
	want, err := read(peer, tip)
	if err != nil || want == "" {
		t.Fatal(want, err)
	}
	if _, err := read(p, tip); err == nil {
		t.Fatal("read a commit before fetching it")
	}
	b.git("fetch", "-q", a.repo.Dir, tip)
	before := p.seen["git commands"]
	if got, err := read(p, tip); err != nil || got != want || p.seen["git commands"] != before {
		t.Fatalf("did not reuse fetched history: %q %v", got, err)
	}
	if got, err := read(peer, "HEAD"); err != nil || got != want || p.seen["git commands"] != before {
		t.Fatal("HEAD did not reuse the matching history", err)
	}
	if got, err := read(p, "HEAD"); err != nil || got == want {
		t.Fatal(got, err)
	}
}
