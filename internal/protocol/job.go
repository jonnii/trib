package protocol

import "time"

// WorkerJob is the job object exchanged by the pool and workers. Keep the
// original capitalized JSON names. An empty Env and a null Env differ.
type WorkerJob struct {
	Check   string
	Command string
	Commit  string
	Files   []string
	Keep    bool
	Once    bool
	Forget  bool
	Env     []string
	Kind    string
	Rank    int
	Aside   bool
	Limit   time.Duration `json:",omitempty"`
}
