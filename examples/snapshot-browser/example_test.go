package main

import (
	"os"
	"testing"

	"github.com/libtmux/libtmux-go/examples/internal/exampletest"
)

func TestMain(m *testing.M) {
	os.Exit(exampletest.Main(m, "go-snapshot-browser"))
}

func TestSnapshotBrowser(t *testing.T) {
	if !exampletest.Borrow(
		t,
		run,
		"session $",
		"window @",
		"pane %",
		"libtmux-snapshot",
	) {
		exampletest.Server(t, run)
	}
}
