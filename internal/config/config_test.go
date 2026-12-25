package config

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestConfigRejectsMistakes(t *testing.T) {
	for name, data := range map[string]string{
		"empty":              "",
		"no stages":          "checks: {a: b}",
		"stage no checks":    "stages: [{name: fast}]",
		"unknown check":      "checks: {a: b}\nstages: [{name: fast, checks: [c]}]",
		"unknown field":      "checks: {a: b}\nstages: [{name: fast, checks: [a], tga: x}]",
		"name with space":    "checks: {a b: c}\nstages: [{name: fast, checks: [a b]}]",
		"empty command":      "checks: {a: \"\"}\nstages: [{name: fast, checks: [a]}]",
		"environment first":  "checks: {a: b}\nstages: [{name: x, checks: [a], environment: \"https://a.example\"}]",
		"environment no URL": "checks: {a: b}\nstages: [{name: x, checks: [a]}, {name: y, checks: [a], environment: staging}]",
		"unknown in check":   "checks: {a: {run: b, file: [c]}}\nstages: [{name: fast, checks: [a]}]",
		"files, no command":  "checks: {a: {files: [c]}}\nstages: [{name: fast, checks: [a]}]",
		"no files":           "checks: {a: {run: b, files: []}}\nstages: [{name: fast, checks: [a]}]",
		"absolute files":     "checks: {a: {run: b, files: [/c]}}\nstages: [{name: fast, checks: [a]}]",
		"files outside":      "checks: {a: {run: b, files: [c, \"!../d\"]}}\nstages: [{name: fast, checks: [a]}]",
		"adapter is a path":  "checks: {a: b}\nstages: [{name: x, checks: [a]}]\nadapters: {stacks: ../x}",
		"unknown event":      "checks: {a: b}\nstages: [{name: x, checks: [a]}]\nhooks: {boom: x}",
		"hook is a command":  "checks: {a: b}\nstages: [{name: x, checks: [a]}]\nhooks: {broken: rm -rf}",
		"unknown adapter":    "checks: {a: b}\nstages: [{name: x, checks: [a]}]\nadapters: {deployment: github}",
		"lands nowhere":      "checks: {a: b}\nstages: [{name: x, checks: [a], lands: true}]",
		"ignore outside":     "ignore: [../a]\nchecks: {a: b}\nstages: [{name: x, checks: [a]}]",
		"ignore but keep":    "ignore: [docs, \"!docs/a\"]\nchecks: {a: b}\nstages: [{name: x, checks: [a]}]",
		"evidence of":        "evidence: everyone\nchecks: {a: b}\nstages: [{name: x, checks: [a]}]",
		"duplicate stage":    "checks: {a: b}\nstages: [{name: x, checks: [a]}, {name: x, checks: [a]}]",
	} {
		if _, err := Parse([]byte(data)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestInvalidMiseChecks(t *testing.T) {
	for _, fields := range []string{
		"mise: []", "mise: null", "mise: [check, null]", "mise: ''", "mise: --help",
		"mise: 'check; true'", "mise: 'check:*'", "mise: check, run: true", "run: false, mise: test",
		"mise: check, mise: test",
	} {
		if _, err := Parse([]byte("checks: {a: {" + fields + "}}\nstages: [{name: fast, checks: [a]}]")); err == nil {
			t.Errorf("accepted %s", fields)
		}
	}
}

const withParams = `
checks:
  quick: "true"
  soak:
    run: soak --for "$budget" --nice "$nice"
    with: {budget: 2m, nice: 10}
  smoke: "true"
stages:
  - {name: fast, checks: [quick]}
  - {name: soak, checks: [soak]}
  - {name: production, environment: "https://x.test/version", checks: [smoke]HOTFIX}
`

func TestChecksTakeParameters(t *testing.T) {
	c, err := Parse([]byte(strings.Replace(withParams, "HOTFIX", ", hotfix: {checks: [fast, {soak: {budget: 1m}}], attest: [\"What  broke?\"]}", 1)))
	if err != nil {
		t.Fatal(err)
	}
	usual := c.Used(c.Stages[1], "soak")
	if got, want := usual.Command(), "export budget='2m'\nexport nice='10'\nsoak --for \"$budget\" --nice \"$nice\""; got != want {
		t.Errorf("command is %q, want %q", got, want)
	}
	uses, limited := c.HotfixUses(c.Stages[2])
	if len(uses) != 2 || !limited || uses[0].Name != "quick" || uses[1].String() != "soak (budget=1m)" {
		t.Fatalf("a hotfix needs %v", uses)
	}
	short := c.Used(Stage{Uses: uses}, "soak")
	if short.Equal(usual) || short.With["budget"] != "1m" || short.With["nice"] != "10" || c.Checks["soak"].With["budget"] != "2m" {
		t.Errorf("a hotfix gets %v", short.With)
	}
	if got := c.Stages[2].Hotfix.Attest[0]; got != "What broke?" {
		t.Errorf("the question is %q", got)
	}
	if got := (Check{Run: "x", With: Params{"a": "it's $b"}}).Script(); got != "export a='it'\\''s $b'\nx" {
		t.Errorf("quoted as %s", got)
	}
	if !RunsMise(Check{Run: misePrefix + "a", With: Params{"a": "b"}}.Script()) {
		t.Error("mise isn't recognized after parameters")
	}
}

func TestHotfixRulesThatMakeNoSense(t *testing.T) {
	for rules, want := range map[string]string{
		"{}":                                     "is empty",
		"{checks: []}":                           "anything would pass",
		"{checks: [nothing]}":                    "neither a stage nor a check",
		"{checks: [production]}":                 "doesn't come before it",
		"{checks: [smoke]}":                      "checks what runs in production",
		"{checks: [{fast: {budget: 1m}}]}":       "is a stage; name the check",
		"{checks: [{soak: {bugdet: 1m}}]}":       "no such parameter",
		"{checks: [{soak: {budget: [1m]}}]}":     "needs a single value",
		"{checks: [{soak: {budget: }}]}":         "needs a single value",
		"{checks: [{soak: {the-budget: 1}}]}":    "variable of the shell",
		"{checks: [{soak: {nice: 1}, quick: }]}": "item by itself",
		"{attest: [a, a]}":                       "empty or there twice",
		"{chekcs: [fast]}":                       `doesn't know the setting "stages.hotfix.chekcs"`,
	} {
		if _, err := Parse([]byte(strings.Replace(withParams, "HOTFIX", ", hotfix: "+rules, 1))); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %s", rules, err, want)
		}
	}
	data := strings.Replace(withParams, "HOTFIX", "", 1)
	if _, err := Parse([]byte(strings.Replace(data, "checks: [quick]}", "checks: [quick], hotfix: {attest: [a]}}", 1))); err == nil || !strings.Contains(err.Error(), "to have an environment") {
		t.Errorf("err = %v", err)
	}
}

func TestTimeToLand(t *testing.T) {
	file := "checks: {test: go test ./...}\nstages: [{name: fast, checks: [test]}]\ndials: {time-to-land: %s}\n"
	if c, err := Parse(fmt.Appendf(nil, file, "10m")); err != nil || c.Dials.TimeToLand != 10*time.Minute {
		t.Errorf("%+v %v", c, err)
	}
	for _, wrong := range []string{"-10m", "soon"} {
		if _, err := Parse(fmt.Appendf(nil, file, wrong)); err == nil {
			t.Errorf("%s is fine", wrong)
		}
	}
}

func TestPromotionHooks(t *testing.T) {
	const stages = "checks: {a: run}\nstages:\n  - {name: fast, checks: [a]}\n  - name: qa\n    checks: [a]\n"
	const deploy = stages + "    environment: https://qa.example/version\n    promotion: "
	c, err := Parse([]byte(deploy + "{required: [audit, signoff], advisory: [risk]}"))
	if err != nil || c.Stages[1].Promotion.Required[1] != "signoff" || c.Stages[1].Promotion.Advisory[0] != "risk" {
		t.Fatalf("promotion hooks: %+v, %v", c, err)
	}
	for _, bad := range []string{
		stages + "    promotion: {required: [audit]}",
		deploy + "{}",
		deploy + "{require: [audit]}",
		deploy + "{required: [../audit]}",
		deploy + "{advisory: [bad name]}",
		deploy + "{required: [audit], advisory: [audit]}",
		deploy + "{required: [audit, audit]}",
		deploy + "{required: [audit]}\noptional: [stages.promotion]",
		deploy + "{required: [audit]}\noptional: [stages.promotion.required]",
	} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
