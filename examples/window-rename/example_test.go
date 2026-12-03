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

func TestWindowRename(t *testing.T) {
	exampletest.Program(t, run)
}

func TestWindowRenameKeepsItsSocketOnKillFailure(t *testing.T) {
	exampletest.ProgramKeepsSocket(t, "work", run)
}
