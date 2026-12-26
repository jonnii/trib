package config

import (
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	stepStages = "checks: {a: run}\nstages:\n  - {name: fast, checks: [a]}\n  - {name: qa, environment: 'https://qa.example/version', checks: [a], deploy: DEPLOY}\nsteps:\n"
	oneStep    = "  release: ops/release\n"
)

func withSteps(deploy, steps string) []byte {
	return []byte(strings.Replace(stepStages, "DEPLOY", deploy, 1) + steps)
}

func TestSteps(t *testing.T) {
	c, err := Parse(withSteps("[release, fly, purge]", oneStep+
		"  purge: {use: cdn, with: {PATH: /tmp, zone: eu}, secrets: [CDN_KEY], limit: 2h}\n"))
	if err != nil {
		t.Fatal(err)
	}
	qa, _ := c.Stage("qa")
	if !slices.Equal(qa.Deploy, []string{"release", "fly", "purge"}) || !c.RollsOut(qa) || c.IsStep("fly") {
		t.Errorf("%+v", qa)
	}
	if s := c.Steps["release"]; s.On != OnWorker || s.Script() != "ops/release" {
		t.Errorf("%+v", s)
	}
	purge := c.Steps["purge"]
	if purge.On != OnServer || purge.Limit != 2*time.Hour || purge.Params()["TRIB_WITH_zone"] != "eu" {
		t.Errorf("%+v", purge)
	}
	if purge.Params()["PATH"] != "" {
		t.Error("whoever changes trib.yaml can say where an installed program finds others")
	}

	// One name can stand alone, and is an adapter unless a step has it.
	for name, rolls := range map[string]bool{"release": true, "fly": false, "[fly]": false, "[fly, fly]": true} {
		c, err := Parse(withSteps(name, oneStep))
		if err != nil {
			t.Fatal(err)
		}
		if qa, _ := c.Stage("qa"); !qa.Deploys() || c.RollsOut(qa) != rolls {
			t.Errorf("%s: %+v", name, qa)
		}
	}
	if c, err := Parse(withSteps("[]", oneStep)); err != nil || c.Stages[1].Deploys() {
		t.Errorf("deploys with nothing: %v", err)
	}
}

func TestStepsThatCannotBe(t *testing.T) {
	for steps, why := range map[string]string{
		"  release: {on: server, run: ops/release}\n": "can't run a command from the repository on the server",
		"  release: {on: moon, use: release}\n":       "worker or server",
		"  release: {run: a, use: b}\n":               "only one of",
		"  release: {secrets: [KEY]}\n":               "needs a command",
		"  release: {use: ../release}\n":              "can't use",
		"  release: {use: a, files: [b]}\n":           "can't have files",
		"  release: {run: a, files: []}\n":            "files is empty",
		"  release: {run: a, secrets: ['KEY=x']}\n":   "names of variables",
		"  release: {run: a, secrets: [KEY, KEY]}\n":  "each once",
		"  release: {run: a, limit: 0s}\n":            "how long the step can take",
		"  release: {run: a, gives: [digest]}\n":      "no field",
		"  Release It: a\n":                           "must be lowercase",
		oneStep + "optional: [steps]\n":               "must not go on without it",
	} {
		if _, err := Parse(withSteps("release", steps)); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v", steps, err)
		}
	}
	if _, err := Parse([]byte("checks: {a: run}\nsteps: {x: run}\nstages: [{name: release, checks: [a]}]")); err == nil {
		t.Error("checks of a stage called release would run where the keys are")
	}
}
