package engine_test

import (
	"testing"

	"github.com/jonnii/trib/internal/engine"
	"github.com/jonnii/trib/internal/server"
)

func TestPromoteOnThePage(t *testing.T) {
	engine.CheckPromoteOnThePage(t, server.Handler)
}

func TestMuteOnThePage(t *testing.T) {
	engine.CheckMutesThroughThePage(t, server.Handler)
}

func TestNewsThroughThePage(t *testing.T) {
	engine.CheckNewsThroughThePage(t, server.Handler)
}

func TestOutputOnThePage(t *testing.T) {
	engine.CheckOutputOnThePage(t, server.Handler)
}

func TestWaitingListensToThePage(t *testing.T) {
	engine.CheckWaitingListens(t, server.Handler)
}
