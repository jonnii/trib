package engine

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
)

// ServiceOutput enables JSON events on the same synchronized stream as diagnostics.
func ServiceOutput(out io.Writer, component string) io.Writer {
	w := &lockedWriter{w: out}
	w.logger = serviceLogger(w, component)
	return w
}

// eventLine is what an event looks like to a person at a terminal. An event without one is only
// for services, such as an error that the command also returns.
type eventLine string

// linef is the line of an event. It goes along with the event's fields, so that both kinds of
// output come from one call. JSON leaves it out.
func linef(format string, args ...any) slog.Attr {
	return slog.Any("line", eventLine(fmt.Sprintf(format, args...)))
}

// lineHandler prints the lines of events, and nothing else about them.
type lineHandler struct{ out io.Writer }

func (h lineHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h lineHandler) WithAttrs([]slog.Attr) slog.Handler       { return h }
func (h lineHandler) WithGroup(string) slog.Handler            { return h }

func (h lineHandler) Handle(_ context.Context, r slog.Record) (err error) {
	r.Attrs(func(a slog.Attr) bool {
		l, ok := a.Value.Any().(eventLine)
		if ok {
			_, err = fmt.Fprintln(h.out, string(l))
		}
		return !ok
	})
	return err
}

// serviceLogger uses Railway's message and level fields. The platform timestamps
// each line when it arrives.
func serviceLogger(out io.Writer, component string) *slog.Logger {
	handler := slog.NewJSONHandler(out, &slog.HandlerOptions{
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if _, ok := a.Value.Any().(eventLine); ok {
				return slog.Attr{}
			}
			if len(groups) == 0 {
				switch a.Key {
				case slog.TimeKey:
					return slog.Attr{}
				case slog.MessageKey:
					a.Key = "message"
				case slog.LevelKey:
					return slog.String("level", strings.ToLower(a.Value.String()))
				}
			}
			return a
		},
	})
	return slog.New(handler).With("component", component)
}

func jobLogger(logger *slog.Logger, job Job) *slog.Logger {
	return logger.With("stage", job.Kind, "check", job.Check, "commit", job.Commit)
}

func logCheckResult(logger *slog.Logger, check string, res Result) {
	if res.jobID != "" {
		logger = logger.With("worker", res.worker, "job_id", res.jobID)
	}
	logger = logger.With("event", "check.completed", "run_ms", res.Run.Milliseconds(),
		"setup_ms", res.Setup.Milliseconds(), "queue_ms", res.Queue.Milliseconds())
	said := func(word string) slog.Attr {
		return linef("  %s  %-12s run %s, setup %s, queue %s", word, check, round(res.Run), round(res.Setup), round(res.Queue))
	}
	if res.Passed {
		logger.Info("Check passed", "result", "passed", said("pass"))
	} else {
		logger.Error("Check failed", "result", "failed", said("FAIL"))
	}
}
