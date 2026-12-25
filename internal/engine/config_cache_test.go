package engine

import (
	"fmt"
	"reflect"
	"testing"

	cfg "github.com/jonnii/trib/internal/config"
)

func TestConfigsAreRememberedApart(t *testing.T) {
	var c configCache
	file := func(n int) string {
		return fmt.Sprintf("checks:\n  good: \"true\"\n  c%d: \"true\"\nstages:\n  - name: fast\n    checks: [good, c%d]\n", n, n)
	}
	for n := range mostConfigs + 5 {
		if got, err := c.parse(file(n)); err != nil || got.Stages[0].Checks[1] != fmt.Sprint("c", n) {
			t.Fatalf("%+v, %v", got, err)
		}
	}
	if len(c.last) != mostConfigs {
		t.Errorf("it has %d", len(c.last))
	}
	last := file(mostConfigs + 4)
	want, err := cfg.Parse([]byte(last))
	if err != nil {
		t.Fatal(err)
	}
	mine, _ := c.parse(last)
	delete(mine.Checks, "good")
	mine.Stages[0].Checks[0], mine.Stages[0].Uses[0].Name, mine.Stages[0].Name = "other", "other", "other"
	if got, err := c.parse(last); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("a change got into what others read: %+v, %v", got, err)
	}
	if _, err := c.parse("stages: 1"); err == nil {
		t.Error("a broken file went through")
	}
}
