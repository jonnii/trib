package engine

import (
	"os"
	"slices"
	"strings"
	"unicode"
)

const (
	// agentTrailer names the agent that made a commit, and the session it did that in.
	agentTrailer = "Trib-Agent"
	// personTrailer names whom an agent works for, if it commits under a name of its own.
	personTrailer = "Trib-Person"

	// These say so where trib can't tell, or gets it wrong.
	agentVariable   = "TRIB_AGENT"
	sessionVariable = "TRIB_SESSION"
	personVariable  = "TRIB_PERSON"
)

// Agent is a coding agent that worked on something. Name says which tool it is, and Session
// tells those of the same tool apart, if the tool says that.
type Agent struct {
	Name    string `json:"name"`
	Session string `json:"session,omitempty"`
}

// Makers says who made some work.
type Makers struct {
	// Person is whom the work belongs to: whoever its agents said they work for, or else
	// its author.
	Person string `json:"person,omitempty"`
	// Agents are those that worked on it, the latest first. There are none if people made
	// it, and none if trib doesn't know.
	Agents []Agent `json:"agents,omitempty"`
}

// harnesses are the tools that trib recognizes by the variables they set for the commands
// they run. Those that are also there when a person uses the same terminal don't count.
// The session is in the first of its variables that is set.
var harnesses = []struct {
	name     string
	sets     []string
	sessions []string
}{
	// In the cloud, the first one stays the same if the session moves to another machine.
	{"claude-code", []string{"CLAUDECODE"}, []string{"CLAUDE_CODE_REMOTE_SESSION_ID", "CLAUDE_CODE_SESSION_ID"}},
	{"codex", []string{"CODEX_THREAD_ID", "CODEX_SANDBOX", "CODEX_CI"}, []string{"CODEX_THREAD_ID"}},
	{"cursor", []string{"CURSOR_AGENT"}, nil},
	{"copilot", []string{"COPILOT_AGENT_SESSION_ID", "COPILOT_CLI"}, []string{"COPILOT_AGENT_SESSION_ID"}},
	{"gemini-cli", []string{"GEMINI_CLI"}, nil},
	{"qwen-code", []string{"QWEN_CODE"}, []string{"QWEN_CODE_SESSION_ID"}},
	{"amp", []string{"AMP_CURRENT_THREAD_ID"}, []string{"AMP_CURRENT_THREAD_ID"}},
	{"opencode", []string{"OPENCODE", "OPENCODE_CLIENT"}, nil},
	{"cline", []string{"CLINE_ACTIVE"}, []string{"CLINE_TASK_ID"}},
	{"antigravity", []string{"ANTIGRAVITY_AGENT"}, nil},
	{"augment", []string{"AUGMENT_AGENT"}, nil},
	{"crush", []string{"CRUSH"}, nil},
	{"goose", []string{"GOOSE_TERMINAL"}, nil},
	{"pi", []string{"PI_CODING_AGENT"}, nil},
}

// thisMaker says who runs trib, going by the environment. Person is empty unless it says so.
func thisMaker(get func(string) string) (m Makers) {
	m.Person = strings.Join(strings.Fields(get(personVariable)), " ")
	var a Agent
	for _, h := range harnesses {
		if !slices.ContainsFunc(h.sets, func(name string) bool { return get(name) != "" }) {
			continue
		}
		a.Name = h.name
		for _, name := range h.sessions {
			if a.Session = get(name); a.Session != "" {
				break
			}
		}
		break
	}
	if a.Name == "" {
		// Several tools set this one. Some put their version behind the name.
		name, version, _ := strings.Cut(get("AI_AGENT"), "_")
		if version != "" && !unicode.IsDigit(rune(version[0])) {
			name += "_" + version
		}
		a.Name = name
	}
	if name := get(agentVariable); name != "" {
		a.Name = name
	}
	if session := get(sessionVariable); session != "" {
		a.Session = session
	}
	// They have to fit in a trailer, as one word each.
	a.Name, a.Session = strings.Join(strings.Fields(a.Name), "-"), strings.Join(strings.Fields(a.Session), "-")
	if a.Name != "" && a.Name != "none" {
		m.Agents = []Agent{a}
	}
	return m
}

// makerHere is who runs this process.
func makerHere() Makers { return thisMaker(os.Getenv) }

// trailers says the same in a commit message.
func (m Makers) trailers() (lines []string) {
	for _, a := range m.Agents {
		line := agentTrailer + ": " + a.Name
		if a.Session != "" {
			line += " session=" + a.Session
		}
		lines = append(lines, line)
	}
	if m.Person != "" {
		lines = append(lines, personTrailer+": "+m.Person)
	}
	return lines
}

// message adds the trailers to a message that ends with a line of them.
func (m Makers) message(message string) string {
	for _, line := range m.trailers() {
		message += line + "\n"
	}
	return message
}

// readMakers reads the values of both trailers. More than one person can be named if work
// was put together, and then it is the first one's.
func readMakers(agents, people []string) (m Makers) {
	for _, value := range agents {
		var a Agent
		for i, field := range strings.Fields(value) {
			if session, ok := strings.CutPrefix(field, "session="); ok {
				a.Session = session
			} else if i == 0 {
				a.Name = field
			}
		}
		if a.Name != "" {
			m.add(Makers{Agents: []Agent{a}})
		}
	}
	for _, name := range people {
		m.add(Makers{Person: strings.TrimSpace(name)})
	}
	return m
}

// add takes in who made something older.
func (m *Makers) add(older Makers) {
	if m.Person == "" {
		m.Person = older.Person
	}
	for _, a := range older.Agents {
		if !slices.Contains(m.Agents, a) {
			m.Agents = append(m.Agents, a)
		}
	}
}

// madeBy says who made some commits, the newest first. Who announced the work or handed it
// over only counts if the commits themselves don't tell, because that can be somebody else.
func madeBy(commits []workCommit, handedOver Makers) (m Makers) {
	var told Makers
	for _, c := range commits {
		if c.says() {
			told.add(c.by)
		} else {
			m.add(c.by)
		}
	}
	told.add(handedOver)
	if len(m.Agents) == 0 {
		m.Agents = told.Agents
	}
	if m.Person == "" {
		m.Person = told.Person
	}
	return m
}

// or names the author if nobody said whom the work belongs to.
func (m Makers) or(author string) Makers {
	if m.Person == "" {
		m.Person = author
	}
	return m
}

// own lists the commits of a branch without those of the one it is stacked on, the newest first.
func (u *unlanded) own(tip, on string) []workCommit {
	var below map[string]bool
	if on != "" {
		below = u.reach(u.tips[on])
	}
	var found []workCommit
	for sha := range u.reach(tip) {
		if c, ok := u.commits[sha]; ok && !below[sha] {
			found = append(found, c)
		}
	}
	slices.SortFunc(found, func(a, b workCommit) int { return a.at - b.at })
	return found
}
