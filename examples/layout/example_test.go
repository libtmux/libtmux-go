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

func TestLayout(t *testing.T) {
	exampletest.ProgramPreservingNamedServer(t, "libtmux-layout", run)
}

func TestLayoutKeepsItsSocketOnKillFailure(t *testing.T) {
	exampletest.ProgramKeepsSocket(t, "work", run)
}
