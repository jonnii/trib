package adapter

import (
	"encoding/json"
	"strings"
	"testing"
)

const commit = "5db743e8c0a1b2c3d4e5f60718293a4b5c6d7e8f"

func TestRead(t *testing.T) {
	pull := func(more string) string {
		return `{"pulls": [{"branch": "a", "into": "main", "number": 1` + more + `}]}`
	}
	review := func(r string) string { return pull(`, "reviews": [` + r + `]`) }
	member := func(branch, into string) string {
		return `{"branch": "` + branch + `", "into": "` + into + `", "number": 1, "commit": "` + commit + `"}`
	}
	for _, c := range []struct {
		answer Answer
		data   string
		want   string // part of the error, or nothing if it is right
	}{
		{&PromotionAnswer{}, "true\n", ""},
		{&PromotionAnswer{}, "false", ""},
		{&PromotionAnswer{}, `{"passed":true}`, ""},
		{&PromotionAnswer{}, `{"passed":false,"reason":"declined"}`, ""},
		{&PromotionAnswer{}, `{"pending":true}`, ""},
		{&PromotionAnswer{}, `{}`, "expected passed"},
		{&PromotionAnswer{}, `{"passed":null}`, "expected passed"},
		{&PromotionAnswer{}, `{"passed":true,"pending":true}`, "expected passed"},
		{&PromotionAnswer{}, `{"passed":"true"}`, "cannot unmarshal"},
		{&MergeAnswer{}, `{"files": []}`, ""},
		{&MergeAnswer{}, `{}`, `no "files"`},
		{&MergeAnswer{}, `{"files": [{"path": "a", "merged": ""}]}`, ""},
		{&MergeAnswer{}, `{"files": [{"path": "a"}]}`, "what a is once merged"},
		{&MergeAnswer{}, `{"files": [{"merged": ""}]}`, "no path"},
		{&MergeAnswer{}, `{"files": [{"path": "a", "merged": ""}, {"path": "a", "merged": "b"}]}`, "twice"},
		{&PullsAnswer{}, `{"pulls": []}`, ""},
		{&PullsAnswer{}, `{"pulls": [], "new": 1}`, ""},
		{&PullsAnswer{}, `{}`, `no "pulls"`},
		{&PullsAnswer{}, `{"pull_requests": []}`, `no "pulls"`},
		{&PullsAnswer{}, `null`, `no "pulls"`},
		{&PullsAnswer{}, `{"pulls": null}`, `no "pulls"`},
		{&PullsAnswer{}, `{"error": "the token expired"}`, `no "pulls"`},
		{&PullsAnswer{}, `[]`, "cannot unmarshal"},
		{&PullsAnswer{}, `{"pulls": []} and more`, "invalid character"},
		{&PullsAnswer{}, pull(``), ""},
		{&PullsAnswer{}, pull(`, "head": "5db743e8"`), "full commit hash"},
		{&PullsAnswer{}, `{"pulls": [{"into": "main", "number": 1}]}`, "no branch"},
		{&PullsAnswer{}, `{"pulls": [{"branch": "a", "number": 1}]}`, "goes into"},
		{&PullsAnswer{}, `{"pulls": [{"branch": "a", "into": "main"}]}`, "no number"},
		{&PullsAnswer{}, `{"pulls": [{"branch": "a", "into": "main", "number": 1}, {"branch": "a", "into": "b", "number": 2}]}`, "two pull requests"},
		{&PullsAnswer{}, review(`{"by": "ann", "says": "approved", "commit": "` + commit + `"}`), ""},
		{&PullsAnswer{}, review(`{"by": "ann", "says": "changes", "time": "2026-12-24T14:00:00Z"}`), ""},
		{&PullsAnswer{}, review(`{"by": "ann", "says": "changes_requested", "commit": "` + commit + `"}`), "changes_requested"},
		{&PullsAnswer{}, review(`{"by": "ann", "says": "approved"}`), "no commit and no time"},
		{&PullsAnswer{}, review(`{"by": "ann", "says": "approved", "commit": "5db743e8"}`), "full commit hash"},
		{&PullsAnswer{}, review(`{"says": "approved", "commit": "` + commit + `"}`), "who it is by"},
		{&PullsAnswer{}, `{"pulls": [], "closed": [{"branch": "a", "into": "main", "number": 1, "ended": "2026-12-24T14:00:00Z"}]}`, "head of #1 was"},
		{&PullsAnswer{}, `{"pulls": [], "closed": [{"branch": "a", "into": "main", "number": 1, "head": "` + commit + `"}]}`, "when #1 was closed"},
		{&StacksAnswer{}, `{"branches": [{"name": "a", "on": "main"}]}`, ""},
		{&StacksAnswer{}, `{}`, `no "branches"`},
		{&StacksAnswer{}, `{"branches": [{"name": "a"}]}`, "what a is on"},
		{&StacksAnswer{}, `{"branches": [{"name": "a", "on": "b"}, {"name": "a", "on": "c"}]}`, "a twice"},
		{&NewsAnswer{}, `{"news": []}`, ""},
		{&NewsAnswer{}, `{"refused": true}`, ""},
		{&NewsAnswer{}, `{}`, `no "news"`},
		{&NewsAnswer{}, `{"news": [{"kind": "starred"}]}`, "starred"},
		{&NewsAnswer{}, `{"refused": true, "news": [{"kind": "pushed"}]}`, "refused"},
		{&DeployAnswer{}, `{"state": "deployed"}`, ""},
		{&DeployAnswer{}, `{"state": "done"}`, `"done"`},
		{&DeployAnswer{}, `{}`, `no "state"`},
		{&RunningAnswer{}, `{"services": []}`, ""},
		{&RunningAnswer{}, `{}`, `no "services"`},
		{&RunningAnswer{}, `{"services": [{"name": "page"}]}`, "no commit"},
		{&WorkersAnswer{}, `{"have": 0}`, ""},
		{&WorkersAnswer{}, `{}`, `no "have"`},
		{&WorkersAnswer{}, `{"have": -1}`, "-1"},
		{&StackPlan{}, `{"members": [` + member("a", "main") + `, ` + member("b", "a") + `]}`, ""},
		{&StackPlan{}, `{}`, `no "members"`},
		{&StackPlan{}, `{"members": []}`, "no members"},
		{&StackPlan{}, `{"members": [` + member("a", "main") + `, ` + member("b", "main") + `]}`, "not into a below it"},
		{&StackPlan{}, `{"members": [{"branch": "a", "into": "main", "number": 1, "commit": "5db743e8"}]}`, "full commit hash"},
		{&StackPlan{}, `{"members": [` + member("a", "main") + `], "combined": ` + member("all", "main") + `}`, "doesn't say that it combines"},
		{&FinishAnswer{}, `{"done": true}`, ""},
		{&FinishAnswer{}, `{"done": false}`, "isn't done"},
		{&FinishAnswer{}, `{}`, `no "done"`},
	} {
		err := Read([]byte(c.data), c.answer)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%T %s: got %v, want %q", c.answer, c.data, err, c.want)
		}
	}
}

// Finding nothing is an answer.
func TestNothingFoundIsAnEmptyList(t *testing.T) {
	for want, answer := range map[string]Answer{
		`{"branches":[]}`: &StacksAnswer{},
		`{"pulls":[]}`:    &PullsAnswer{},
		`{"news":[]}`:     &NewsAnswer{},
		`{"services":[]}`: &RunningAnswer{},
	} {
		data, err := json.Marshal(answer)
		if err != nil || string(data) != want {
			t.Errorf("%T is %s, %v; want %s", answer, data, err, want)
		}
		if err := Read(data, answer); err != nil {
			t.Errorf("%s: %v", data, err)
		}
	}
}
