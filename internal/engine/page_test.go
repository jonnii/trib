package engine_test

import (
	"testing"

	"github.com/jonnii/trib/internal/engine"
	"github.com/jonnii/trib/internal/server"
)

func TestPromoteOnThePage(t *testing.T) {
	engine.CheckPromoteOnThePage(t, server.Handler)
}
