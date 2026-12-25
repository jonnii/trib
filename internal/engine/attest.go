package engine

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// A project can ask questions of whoever hands a hotfix over. The answers travel with the
// request, and trib puts them into the commit that lands it. They are somebody's word, for
// the person who decides about the promotion, and prove nothing.
const (
	askedTrailer    = "Trib-Asked"
	answeredTrailer = "Trib-Answered" // each comes after what was asked
	attestedTrailer = "Trib-Attested-By"
)

// Attestation is what somebody answered.
type Attestation struct {
	// Person is who handed the hotfix over, or whom the agent that did works for.
	Person  string   `json:"person,omitempty"`
	Agent   *Agent   `json:"agent,omitempty"`
	Answers []Answer `json:"answers"`
}

type Answer struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

func (a *Attestation) trailers() (lines []string) {
	if a == nil {
		return nil
	}
	for _, said := range a.Answers {
		lines = append(lines, askedTrailer+": "+said.Question, answeredTrailer+": "+said.Answer)
	}
	by := a.Person
	if a.Agent != nil {
		by += " agent=" + a.Agent.Name
		if a.Agent.Session != "" {
			by += " session=" + a.Agent.Session
		}
	}
	return append(lines, attestedTrailer+": "+strings.TrimSpace(by))
}

// readAttestation returns nil if a commit message has no answers.
func readAttestation(message string) *Attestation {
	asked, answered := said(message, askedTrailer), said(message, answeredTrailer)
	if len(asked) == 0 || len(asked) != len(answered) {
		return nil
	}
	a := &Attestation{}
	for i, question := range asked {
		a.Answers = append(a.Answers, Answer{question, answered[i]})
	}
	for _, by := range said(message, attestedTrailer) {
		person, agent, found := strings.Cut(" "+by, " agent=")
		a.Person = strings.TrimSpace(person)
		if found {
			name, session, _ := strings.Cut(agent, " session=")
			a.Agent = &Agent{Name: name, Session: session}
		}
	}
	return a
}

// unanswered returns the questions without an answer.
func (a *Attestation) unanswered(questions []string) (open []string) {
	for _, question := range questions {
		if a == nil || !slices.ContainsFunc(a.Answers, func(s Answer) bool { return s.Question == question && s.Answer != "" }) {
			open = append(open, question)
		}
	}
	return open
}

// by says who gave the answers.
func (a *Attestation) by() string {
	switch {
	case a.Agent == nil:
		return cmp.Or(a.Person, "somebody")
	case a.Person == "":
		return a.Agent.Name
	}
	return a.Agent.Name + " for " + a.Person
}

// attest pairs answers with the questions, in their order. Without any answers it takes those
// that the same commits were handed over with before. It returns nil if there is nothing to
// say, and whether what it returns is new.
func (t *Trib) attest(target, branch, head, stage string, questions, answers []string) (a *Attestation, fresh bool, err error) {
	if len(questions) == 0 {
		if len(answers) > 0 {
			return nil, false, fmt.Errorf("%s asks no questions about its hotfixes, so leave out -answer", stage)
		}
		return nil, false, nil
	}
	markers, err := t.repo.markers(target)
	if err != nil {
		return nil, false, err
	}
	var before *Attestation
	if m, ok := requestFor(markers, branch, head); ok {
		message, err := t.repo.git("log", "-1", "--format=%B", m.id)
		if err != nil {
			return nil, false, err
		}
		before = readAttestation(message)
	}
	if len(answers) == 0 && len(before.unanswered(questions)) == 0 {
		return before, false, nil
	}
	a = &Attestation{Person: t.by.Person}
	if len(t.by.Agents) > 0 {
		a.Agent = &t.by.Agents[0]
	}
	if a.Person == "" {
		a.Person, _ = t.repo.git("config", "--get", "user.name") // nobody has to have one
	}
	for i, question := range questions {
		if i < len(answers) {
			a.Answers = append(a.Answers, Answer{question, strings.Join(strings.Fields(answers[i]), " ")})
		}
	}
	if len(answers) > len(questions) || len(a.unanswered(questions)) > 0 {
		return nil, false, askFor(stage, questions, len(answers))
	}
	return a, before == nil || !slices.Equal(before.Answers, a.Answers), nil
}

// askFor says how to answer, to whoever didn't.
func askFor(stage string, questions []string, got int) error {
	var how strings.Builder
	fmt.Fprintf(&how, "a hotfix for %s needs an answer to each of these, and this has %d of %d:\n", stage, got, len(questions))
	for i, question := range questions {
		fmt.Fprintf(&how, "  %d. %s\n", i+1, question)
	}
	how.WriteString("answer them in that order, from what you know and did:\n  trib land -hotfix " + stage)
	for i := range questions {
		fmt.Fprintf(&how, " -answer \"%d ...\"", i+1)
	}
	how.WriteString("\nwhoever decides about the promotion reads the answers")
	return errors.New(how.String())
}
