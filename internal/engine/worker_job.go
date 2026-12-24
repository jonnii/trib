package engine

import (
	"github.com/jonnii/trib/internal/engine/scheduler"
	"github.com/jonnii/trib/internal/protocol"
)

// SentJob is a job on its way to a worker.
type SentJob struct {
	ID     string             `json:"id"`
	Since  string             `json:"since,omitempty"`
	Doubts bool               `json:"doubts,omitempty"`
	Calls  bool               `json:"calls,omitempty"` // the worker can say how it goes in several calls
	Job    protocol.WorkerJob `json:"job"`
}

func (j Job) wire() protocol.WorkerJob {
	return protocol.WorkerJob{
		Check:   j.Check,
		Command: j.Command,
		Commit:  j.Commit,
		Files:   j.Files,
		Keep:    j.Keep,
		Once:    j.Once,
		Forget:  j.Forget,
		Env:     j.Env,
		Kind:    j.Kind,
		Rank:    j.Rank,
		Aside:   j.Aside,
	}
}

func (sent SentJob) execution() Job {
	j := sent.Job
	return Job{
		Check:    j.Check,
		Command:  j.Command,
		Commit:   j.Commit,
		Files:    j.Files,
		Keep:     j.Keep,
		Once:     j.Once,
		Forget:   j.Forget,
		Env:      j.Env,
		Kind:     j.Kind,
		Priority: scheduler.Priority{Rank: j.Rank, Aside: j.Aside},
		Since:    sent.Since,
	}
}
