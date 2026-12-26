package protocol

import "time"

// CheckName identifies a check and its reusable working directory.
type CheckName string

// StageName selects the workers eligible to run a job.
type StageName string

// JobSpec describes the check to run and the input it sees.
type JobSpec struct {
	Check   CheckName
	Command string
	Commit  string
	// Files are the patterns that chose what is in the commit, if it isn't everything.
	Files []string
	// Keep lets the job start from what earlier runs of the check left behind, if
	// the backend has any of it. Otherwise it starts with nothing but the files.
	Keep bool
	// Once takes the first answer, even if what earlier runs left could be what makes
	// the job fail. It is for when a failure only leads to more runs.
	Once bool
	// Forget deletes all of that first, because it can't be trusted.
	Forget bool
	// Env names the variables the command gets in addition to the essentials.
	// A nil Env inherits all variables, and an empty Env keeps only the essentials.
	Env  []string
	Kind StageName
	// Tests is a pattern for the test reports that the command writes.
	Tests string `json:",omitempty"`
	// Muted has the IDs of tests whose failures may not count. If only those failed, the job
	// doesn't have to run again to make sure.
	Muted []string `json:",omitempty"`
	// Step says that the command changes something elsewhere, so it runs once and never again by
	// itself. Secrets names what it gets from the worker.
	Step    bool     `json:",omitempty"`
	Secrets []string `json:",omitempty"`
	// Gives names the values that a step leaves for others.
	Gives []string `json:",omitempty"`
}

// WorkerJob is the job object exchanged by the pool and workers. Keep the
// original capitalized JSON names and field order.
type WorkerJob struct {
	JobSpec
	Rank  int
	Aside bool
	Limit time.Duration `json:",omitempty"`
}
