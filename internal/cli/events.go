package cli

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/jonnii/trib/internal/engine"
)

// Only the initial history is limited by -n. Print subsequent batches in full.
func eventPrinter(out io.Writer, branch string, n int, asJSON, follow bool) func([]engine.Event) error {
	first := true
	encoder := json.NewEncoder(out)
	return func(events []engine.Event) error {
		if first {
			first = false
			if len(events) == 0 && !follow {
				_, err := fmt.Fprintf(out, "nothing has been written down about %s yet; trib watch does that\n", branch)
				return err
			}
			events = events[max(0, len(events)-n):]
		}
		for _, e := range events {
			if asJSON {
				if err := encoder.Encode(e); err != nil {
					return err
				}
			} else if _, err := fmt.Fprintf(out, "%s  %s\n", e.Time.Local().Format("2006-01-02 15:04:05"), e); err != nil {
				return err
			}
		}
		return nil
	}
}
