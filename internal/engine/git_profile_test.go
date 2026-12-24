package engine

import (
	"flag"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"sync"
	"time"
)

// Use go test -v ./internal/engine -git.profile to see which Git operations
// a test paid for. Subprocess CPU works even inside a simulated clock.
var profileGit = flag.Bool("git.profile", false, "report Git process counts and CPU by test repository and command")

var requestDates sync.Map // test repository -> committer date for its next request

// earlierRequest dates the first handover before the next, even if Git
// creates both in the same second. Other repositories keep their own clock.
func (f *fixture) earlierRequest() {
	requestDates.Store(f.repo.Dir, time.Now().Add(-time.Minute).Format(time.RFC3339))
	f.t.Cleanup(func() { requestDates.Delete(f.repo.Dir) })
}

type gitCost struct {
	runs int
	cpu  time.Duration
}

var gitCosts = map[string]gitCost{}
var costsMu sync.Mutex

func testGit(cmd *exec.Cmd) error {
	args := cmd.Args[1:]
	for len(args) > 2 && args[0] == "-c" {
		args = args[2:]
	}
	op := args[0]
	if op == "commit-tree" {
		if date, ok := requestDates.LoadAndDelete(cmd.Dir); ok {
			cmd.Env = append(cmd.Environ(), "GIT_COMMITTER_DATE="+date.(string))
		}
	}
	err := cmd.Run()
	if *profileGit && cmd.ProcessState != nil {
		key := cmd.Dir + " " + op
		costsMu.Lock()
		cost := gitCosts[key]
		cost.runs++
		cost.cpu += cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime()
		gitCosts[key] = cost
		costsMu.Unlock()
	}
	return err
}

func reportGitCosts() {
	costsMu.Lock()
	defer costsMu.Unlock()
	for _, key := range slices.Sorted(maps.Keys(gitCosts)) {
		cost := gitCosts[key]
		fmt.Printf("git.profile %d %s %s\n", cost.runs, cost.cpu, key)
	}
}
