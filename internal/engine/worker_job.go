package engine

import (
	"github.com/jonnii/trib/internal/protocol"
)

// SentJob is a job on its way to a worker.
type SentJob struct {
	ID     string             `json:"id"`
	Since  string             `json:"since,omitempty"`
	Doubts bool               `json:"doubts,omitempty"`
	Prints bool               `json:"prints,omitempty"` // somebody may want to see what it prints
	Calls  bool               `json:"calls,omitempty"`  // the worker can say how it goes in several calls
	Job    protocol.WorkerJob `json:"job"`
	// Question is there instead of a job, only for workers that offer a merge tool.
	Question *SentQuestion `json:"question,omitempty"`
}

func (j Job) wire() protocol.WorkerJob {
	return protocol.WorkerJob{
		Check:   string(j.Check),
		Command: j.Command,
		Commit:  j.Commit,
		Files:   j.Files,
		Keep:    j.Keep,
		Once:    j.Once,
		Forget:  j.Forget,
		Env:     j.Env,
		Kind:    string(j.Kind),
		Rank:    j.Rank,
		Aside:   j.Aside,
		Limit:   j.Limit,
	}
}

func (sent SentJob) execution() Job {
	j := sent.Job
	return Job{
		Check:   CheckName(j.Check),
		Command: j.Command,
		Commit:  j.Commit,
		Files:   j.Files,
		Keep:    j.Keep,
		Once:    j.Once,
		Forget:  j.Forget,
		Env:     j.Env,
		Kind:    StageName(j.Kind),
		Rank:    j.Rank, Aside: j.Aside,
		Limit: j.Limit,
		Since: sent.Since,
	}
}
