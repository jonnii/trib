package engine

import (
	"context"
	"fmt"
	"testing"
)

func TestTheAgentIsKnownFromItsEnvironment(t *testing.T) {
	t.Parallel()
	type env map[string]string
	for _, c := range []struct {
		env  env
		want string
	}{
		{env{}, "{ []}"},
		{env{"CLAUDECODE": "1", "CLAUDE_CODE_SESSION_ID": "a"}, "{ [{claude-code a}]}"},
		{env{"CLAUDECODE": "1", "CLAUDE_CODE_SESSION_ID": "a", "CLAUDE_CODE_REMOTE_SESSION_ID": "b", "AI_AGENT": "x"}, "{ [{claude-code b}]}"},
		{env{"CODEX_THREAD_ID": "t"}, "{ [{codex t}]}"},
		{env{"GEMINI_CLI": "1"}, "{ [{gemini-cli }]}"},
		{env{"AI_AGENT": "some-tool_2-1_agent"}, "{ [{some-tool }]}"},
		{env{"AI_AGENT": "some_tool"}, "{ [{some_tool }]}"},
		{env{"CLAUDECODE": "1", "CLAUDE_CODE_SESSION_ID": "a", "TRIB_AGENT": "our reviewer"}, "{ [{our-reviewer a}]}"},
		{env{"TRIB_AGENT": "ours", "TRIB_SESSION": "7", "TRIB_PERSON": " Ann \n Lee "}, "{Ann Lee [{ours 7}]}"},
		{env{"CLAUDECODE": "1", "TRIB_AGENT": "none"}, "{ []}"},
		{env{"TRIB_SESSION": "7"}, "{ []}"},
	} {
		if got := fmt.Sprint(thisMaker(func(name string) string { return c.env[name] })); got != c.want {
			t.Errorf("%v: got %s, want %s", c.env, got, c.want)
		}
	}
}

func agent(name, session string) Makers { return Makers{Agents: []Agent{{name, session}}} }

func (f *fixture) wantMakers(what string, got Makers, want string) {
	f.t.Helper()
	if s := fmt.Sprint(got); s != want {
		f.t.Errorf("%s: made by %s, want %s", what, s, want)
	}
}

func TestWorkSaysWhichAgentsMadeIt(t *testing.T) {
	a, b := twoMachines(t)
	author := a.git("log", "-1", "--format=%an")
	a.git("fetch", "-q", "origin")
	a.git("switch", "-q", "-c", "work", "origin/main")

	// Whoever announces work counts until a commit says who does it.
	a.by = agent("planner", "")
	a.start("Something")
	b.wantMakers("announced", b.queued().Branches[0].Makers, "{"+author+" [{planner }]}")

	for i, session := range []string{"one", "two", "two"} {
		a.by = agent("codex", session)
		a.write(fmt.Sprint("file", i), "")
		if err := a.Commit(context.Background(), CommitOptions{}, []string{"-m", "change"}); err != nil {
			t.Fatal(err)
		}
	}
	a.git("push", "-q", "origin", "HEAD")
	b.wantMakers("pushed", b.queued().Branches[0].Makers, "{"+author+" [{codex two} {codex one}]}")

	// Another branch on top only has its own.
	a.git("switch", "-q", "-c", "top")
	a.by = Makers{Person: "Ann Lee", Agents: []Agent{{"claude-code", "x"}}}
	a.write("top", "")
	if err := a.Commit(context.Background(), CommitOptions{}, []string{"-m", "on top"}); err != nil {
		t.Fatal(err)
	}
	a.git("push", "-q", "origin", "HEAD")
	for _, branch := range b.queued().Branches {
		if branch.Name == "top" {
			b.wantMakers("on top", branch.Makers, "{Ann Lee [{claude-code x}]}")
		}
	}

	a.by = agent("lander", "")
	a.handOverBranch("work")
	b.wantMakers("in line", b.queued().Requests[0].Makers, "{"+author+" [{codex two} {codex one}]}")
	a.handOverBranch("top")
	for range 2 {
		if err := b.tick(); err != nil {
			t.Fatal(err)
		}
	}
	s, err := b.Snapshot(context.Background(), "main")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Queue.Requests) > 0 || len(s.Commits) < 2 {
		t.Fatalf("not landed: %+v", s.Queue.Requests)
	}
	b.wantMakers("landed on top", s.Commits[0].Makers, "{Ann Lee [{claude-code x}]}")
	b.wantMakers("landed", s.Commits[1].Makers, "{"+author+" [{codex two} {codex one}]}")
}

// Commits can come from anywhere. Whoever hands them over is the best guess then.
func TestPlainCommitsLandWithOrWithoutAnAgent(t *testing.T) {
	a, b := twoMachines(t)
	author := a.git("log", "-1", "--format=%an")
	a.work("person", "one", "")
	a.handOver()
	b.wantMakers("a person's", b.queued().Requests[0].Makers, "{"+author+" []}")
	if err := b.tick(); err != nil {
		t.Fatal(err)
	}
	a.work("agent", "two", "")
	a.by = agent("codex", "one")
	a.handOver()
	b.wantMakers("an agent's", b.queued().Requests[0].Makers, "{"+author+" [{codex one}]}")
	if err := b.tick(); err != nil {
		t.Fatal(err)
	}
	s, err := b.Snapshot(context.Background(), "main")
	if err != nil {
		t.Fatal(err)
	}
	b.wantMakers("an agent's", s.Commits[0].Makers, "{"+author+" [{codex one}]}")
	b.wantMakers("a person's", s.Commits[1].Makers, "{"+author+" []}")

	// A strange trailer mustn't get in anyone's way.
	a.git("switch", "-q", "-c", "odd", "main")
	a.write("three", "")
	a.git("commit", "-q", "-m", "odd\n\nTrib-Agent: session=x\nTrib-Agent:  \nTrib-Person: Ann\n  Lee")
	a.git("push", "-q", "origin", "HEAD")
	b.wantMakers("odd", b.queued().Branches[0].Makers, "{Ann Lee []}")
}
