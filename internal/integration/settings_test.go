package integration

import (
	"os"
	"testing"

	"github.com/jonnii/trib/internal/config"
)

// An older version checks and lands changes to trib.yaml here, and goes without what is
// optional. This is the only one that can tell a typo from a new setting.
func TestThisVersionKnowsAllOfItsOwnSettings(t *testing.T) {
	data, err := os.ReadFile("../../trib.yaml")
	if err != nil {
		t.Fatal(err)
	}
	c, err := config.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Skipped) > 0 {
		t.Errorf("trib.yaml sets %q, which nothing reads", c.Skipped)
	}
}
