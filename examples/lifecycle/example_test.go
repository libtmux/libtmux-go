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

func TestLifecycleProgram(t *testing.T) {
	printed := exampletest.Output(t, run)
	exampletest.MatchesFile(t, printed, "output.txt")
}
