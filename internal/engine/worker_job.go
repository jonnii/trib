package engine

import "github.com/jonnii/trib/internal/protocol"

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
	return protocol.WorkerJob{JobSpec: j.JobSpec, Rank: j.Rank, Aside: j.Aside, Limit: j.Limit}
}

func (sent SentJob) execution() Job {
	return Job{
		JobSpec: sent.Job.JobSpec,
		Rank:    sent.Job.Rank,
		Aside:   sent.Job.Aside,
		Limit:   sent.Job.Limit,
		Since:   sent.Since,
	}
}
