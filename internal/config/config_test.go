package config

import "testing"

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
		"ignore outside":     "ignore: [../a]\nchecks: {a: b}\nstages: [{name: x, checks: [a]}]",
		"ignore but keep":    "ignore: [docs, \"!docs/a\"]\nchecks: {a: b}\nstages: [{name: x, checks: [a]}]",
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
