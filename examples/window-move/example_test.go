package main

import (
	"os"
	"testing"

	"github.com/libtmux/libtmux-go/examples/internal/exampletest"
	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
)

func TestMain(m *testing.M) {
	os.Exit(tmuxtest.Main(m))
}

func TestWindowMove(t *testing.T) {
	exampletest.Program(t, run)
}

func TestWindowMoveKeepsItsSocketOnKillFailure(t *testing.T) {
	exampletest.ProgramKeepsSocket(t, "source", run)
}
