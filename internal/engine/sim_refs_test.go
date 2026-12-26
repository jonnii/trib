package engine

import (
	"bufio"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"testing"
)

// Simulated client and watcher clones and their bare origin have fixed config and no hooks.
// Keep Git running for its lifetime, with one transaction per original
// command. Faults still apply before each command in party.run.
type simRefWriter struct {
	mu  sync.Mutex
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Reader
}

func (w *simRefWriter) update(p *party, dir string, env []string, input string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cmd == nil {
		cmd := exec.Command("git", "update-ref", "--stdin")
		cmd.Dir, cmd.Env = dir, env
		in, err := cmd.StdinPipe()
		if err != nil {
			return err
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			in.Close()
			return err
		}
		// Avoid a background pipe copier that would stall the simulated clock.
		cmd.Stderr = cmd.Stdout
		if err := cmd.Start(); err != nil {
			return err
		}
		p.count("git commands")
		w.cmd, w.in, w.out = cmd, in, bufio.NewReader(out)
	}
	if _, err := io.WriteString(w.in, "start\n"+input+"commit\n"); err != nil {
		w.stop()
		return err
	}
	for _, want := range []string{"start: ok\n", "commit: ok\n"} {
		got, err := w.out.ReadString('\n')
		if err != nil || got != want {
			// A rejected lease kills update-ref. Never replay an uncertain write.
			w.stop()
			if err != nil {
				return err
			}
			return fmt.Errorf("update-ref: %s", got)
		}
	}
	return nil
}

func (w *simRefWriter) stop() {
	w.in.Close()
	io.Copy(io.Discard, w.out)
	w.cmd.Wait()
	profileCommand(w.cmd, "update-ref")
	w.cmd = nil
}

func (w *simRefWriter) close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cmd != nil {
		w.stop()
	}
}

func TestSimulationRefTransactions(t *testing.T) {
	_, f, p := simulationClones(t)
	p.refs = new(simRefWriter)
	defer p.refs.close()
	head := f.git("rev-parse", "HEAD")
	write := func(input string) error { return p.refs.update(p, f.repo.Dir, nil, input) }
	create := "create refs/trib/a " + head + "\n"
	if err := write(create); err != nil {
		t.Fatal(err)
	}
	if err := write("create refs/trib/b " + head + "\n" + create); err == nil {
		t.Fatal("stale lease accepted")
	}
	if got, err := f.repo.ref("refs/trib/b"); err != nil || got != "" {
		t.Fatal("partial update", got, err)
	}
	if err := write("delete refs/trib/a " + head + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := write(create); err != nil {
		t.Fatal(err)
	}
	if p.seen["git commands"] != 2 {
		t.Fatal(p.seen)
	}
}
