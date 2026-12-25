package engine

import (
	"flag"
	"fmt"
	"maps"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// Use go test -v ./internal/engine -git.profile to see which Git operations
// a test paid for. Subprocess CPU works even inside a simulated clock.
var profileGit = flag.Bool("git.profile", false, "report Git process counts and CPU by test repository and command")

// Use -git.callers instead to aggregate the same costs across repositories.
var profileCallers = flag.Bool("git.callers", false, "report Git process counts and CPU by engine caller and command")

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
	if (*profileGit || *profileCallers) && cmd.ProcessState != nil {
		group := cmd.Dir
		if *profileCallers {
			group = gitCaller()
		}
		key := group + " " + op
		costsMu.Lock()
		cost := gitCosts[key]
		cost.runs++
		cost.cpu += cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime()
		gitCosts[key] = cost
		costsMu.Unlock()
	}
	return err
}

// Keep the operation and its callers together so shared helpers like
// Repo.log don't hide the code responsible for a history walk.
func gitCaller() string {
	var pcs [32]uintptr
	n := runtime.Callers(2, pcs[:])
	frames := runtime.CallersFrames(pcs[:n])
	var path []string
	for more := true; more && len(path) < 3; {
		var frame runtime.Frame
		frame, more = frames.Next()
		_, name, ok := strings.Cut(frame.Function, "/internal/engine.")
		if !ok || strings.HasSuffix(frame.File, "_test.go") {
			continue
		}
		switch name {
		case "Repo.run", "Repo.ask", "Repo.git", "Repo.fetchSince":
			continue
		}
		path = append(path, name)
	}
	if len(path) == 0 {
		return "fixture"
	}
	return strings.Join(path, "<-")
}

func reportGitCosts() {
	costsMu.Lock()
	defer costsMu.Unlock()
	for _, key := range slices.Sorted(maps.Keys(gitCosts)) {
		cost := gitCosts[key]
		fmt.Printf("git.profile %d %s %s\n", cost.runs, cost.cpu, key)
	}
}
