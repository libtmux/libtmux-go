package main

import (
	"context"
	"os"
	"testing"

	"github.com/libtmux/libtmux-go/examples/internal/exampletest"
	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
)

func TestMain(m *testing.M) {
	os.Exit(tmuxtest.Main(m))
}

func TestFilterQuery(t *testing.T) {
	exampletest.Server(t, run)
}

func TestStandaloneFilterQuery(t *testing.T) {
	exampletest.ProgramPreservingNamedServer(
		t, "libtmux-filter-query", func(context.Context) error { return start() },
	)
}
