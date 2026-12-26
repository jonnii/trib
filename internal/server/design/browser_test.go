package design

import (
	"bufio"
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// browser talks to Chromium in its own protocol over a pair of pipes, one message after the
// other. https://chromedevtools.github.io/devtools-protocol lists what it understands.
type browser struct {
	in   *os.File
	out  *bufio.Reader
	last int
	// trouble is what went wrong in the tab with the page that is open now.
	trouble []string
	// limit ends a browser that hangs.
	limit *time.Timer
}

// patience is how long one page may take.
const patience = time.Minute

// grace is how long it may still take once a script in it failed.
const grace = 3 * time.Second

func open(t *testing.T, path string) *browser {
	t.Helper()
	theirIn, in, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	out, theirOut, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	var said bytes.Buffer
	// It has no sandbox because checks run in a container, and it only opens our own page.
	cmd := exec.Command(path, "--headless", "--no-sandbox", "--disable-gpu", "--disable-dev-shm-usage", "--no-first-run", "--hide-scrollbars",
		// Headless Chromium can report no hover device. Give the worker squares a mouse.
		"--blink-settings=primaryHoverType=2,availableHoverTypes=2",
		"--disable-background-networking", "--user-data-dir="+t.TempDir(), "--remote-debugging-pipe")
	cmd.ExtraFiles = []*os.File{theirIn, theirOut} // it expects them as 3 and 4
	cmd.Stderr, cmd.WaitDelay = &said, time.Second
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	theirIn.Close()
	theirOut.Close()
	// One that hangs ends the pipe, and so whatever waits for an answer. That counts from the last
	// page, since all of them together can take minutes on a busy machine.
	limit := time.AfterFunc(patience, func() { cmd.Process.Kill() })
	t.Cleanup(func() {
		limit.Stop()
		in.Close()
		cmd.Process.Kill()
		cmd.Wait()
		out.Close()
		if t.Failed() {
			t.Logf("%s said:\n%s", path, said.Bytes())
		}
	})
	return &browser{in: in, out: bufio.NewReader(out), limit: limit}
}

// call asks for something in a tab, or of the browser itself without one, and puts the answer
// in result.
func (b *browser) call(tab, method string, params map[string]any, result any) error {
	b.last++
	ask, err := json.Marshal(struct {
		ID      int            `json:"id"`
		Session string         `json:"sessionId,omitempty"`
		Method  string         `json:"method"`
		Params  map[string]any `json:"params,omitempty"`
	}{b.last, tab, method, params})
	if err != nil {
		return err
	}
	if _, err := b.in.Write(append(ask, 0)); err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	for {
		text, err := b.out.ReadBytes(0)
		if err != nil {
			return fmt.Errorf("%s: the browser is gone: %w", method, err)
		}
		var reply struct {
			event
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(text[:len(text)-1], &reply); err != nil {
			return err
		}
		switch {
		case reply.ID != b.last: // something that happened
			if what := reply.trouble(); what != "" {
				b.trouble = append(b.trouble, what)
			}
			continue
		case reply.Error != nil:
			return fmt.Errorf("%s: %s", method, reply.Error.Message)
		case result == nil:
			return nil
		}
		return json.Unmarshal(reply.Result, result)
	}
}

// event is something that happened in a tab, without anybody asking for it.
type event struct {
	Method string `json:"method"`
	Params struct {
		Exception struct {
			Text      string `json:"text"`
			URL       string `json:"url"`
			Line      int    `json:"lineNumber"`
			Exception struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
		Entry struct {
			Source string `json:"source"`
			Level  string `json:"level"`
			Text   string `json:"text"`
			URL    string `json:"url"`
		} `json:"entry"`
	} `json:"params"`
}

// trouble says what is wrong if a script failed or isn't there, and nothing for other events.
func (e event) trouble() string {
	switch x, l := e.Params.Exception, e.Params.Entry; {
	case e.Method == "Runtime.exceptionThrown":
		return fmt.Sprintf("%s:%d: %s", x.URL, x.Line+1, cmp.Or(x.Exception.Description, x.Text))
	case e.Method == "Log.entryAdded" && l.Source == "network" && l.Level == "error" && strings.HasSuffix(l.URL, ".js"):
		return l.URL + ": " + l.Text
	}
	return ""
}

// faults opens a page in a new tab of this size and returns what it says about itself.
func (b *browser) faults(url string, width, height int) ([]string, error) {
	b.limit.Reset(patience)
	b.trouble = nil
	var target struct {
		ID string `json:"targetId"`
	}
	if err := b.call("", "Target.createTarget", map[string]any{"url": "about:blank"}, &target); err != nil {
		return nil, err
	}
	defer b.call("", "Target.closeTarget", map[string]any{"targetId": target.ID}, nil)
	var tab struct {
		ID string `json:"sessionId"`
	}
	if err := b.call("", "Target.attachToTarget", map[string]any{"targetId": target.ID, "flatten": true}, &tab); err != nil {
		return nil, err
	}
	if err := b.call(tab.ID, "Emulation.setDeviceMetricsOverride", map[string]any{"width": width, "height": height, "deviceScaleFactor": 1, "mobile": false}, nil); err != nil {
		return nil, err
	}
	for _, news := range []string{"Runtime.enable", "Log.enable"} {
		if err := b.call(tab.ID, news, nil, nil); err != nil {
			return nil, err
		}
	}
	if err := b.call(tab.ID, "Page.navigate", map[string]any{"url": url}, nil); err != nil {
		return nil, err
	}
	// Asked again and again, because a question that waits in the tab is lost when the page
	// takes the place of the blank one.
	end, waiting := time.Now().Add(patience/2), false
	for ; time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		var said struct {
			Result struct {
				Value *[]string `json:"value"`
			} `json:"result"`
		}
		if err := b.call(tab.ID, "Runtime.evaluate", map[string]any{"returnByValue": true, "expression": `
			document.documentElement?.dataset.faults == null ? null : [...document.querySelectorAll("#faults li")].map(li => li.textContent)`}, &said); err != nil {
			return nil, err
		}
		if said.Result.Value != nil {
			return *said.Result.Value, nil
		}
		// A page whose script can't load never says anything. One that is only broken in part
		// still lists what it found, so it gets a moment for that.
		if soon := time.Now().Add(grace); len(b.trouble) > 0 && soon.Before(end) && !waiting {
			end, waiting = soon, true
		}
	}
	return nil, errors.New(strings.Join(append([]string{"the page didn’t get to measuring itself"}, b.trouble...), "\n"))
}
