package main

import (
	"os"
	"testing"

	"github.com/libtmux/libtmux-go/examples/internal/exampletest"
)

func TestMain(m *testing.M) {
	os.Exit(exampletest.Main(m, "go-planned-build"))
}

func TestPlannedBuild(t *testing.T) {
	if !exampletest.Borrow(
		t,
		run,
		"rendered when the split has reported its pane",
		"tmux invocation carrying steps",
		`stdout ["editor"]`,
	) {
		exampletest.Server(t, run)
	}
}
