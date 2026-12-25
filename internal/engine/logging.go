package engine

import (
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

// serviceLogger uses Railway's message and level fields. The platform timestamps
// each line when it arrives.
func serviceLogger(out io.Writer, component string) *slog.Logger {
	handler := slog.NewJSONHandler(out, &slog.HandlerOptions{
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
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

func logCheckResult(logger *slog.Logger, res Result) {
	if res.jobID != "" {
		logger = logger.With("worker", res.worker, "job_id", res.jobID)
	}
	logger = logger.With("event", "check.completed", "run_ms", res.Run.Milliseconds(),
		"setup_ms", res.Setup.Milliseconds(), "queue_ms", res.Queue.Milliseconds())
	if res.Passed {
		logger.Info("Check passed", "result", "passed")
	} else {
		logger.Error("Check failed", "result", "failed")
	}
}
