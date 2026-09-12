package main

import (
	"context"
	"os"
	"testing"

	"github.com/libtmux/libtmux-go/examples/internal/exampletest"
	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmux/tmuxtest"
)

func TestMain(m *testing.M) {
	os.Exit(exampletest.Main(m, "go-fast-path"))
}

func TestFastPath(t *testing.T) {
	runChecked := func(ctx context.Context, server tmux.Server) error {
		tmuxtest.RequireVersion(ctx, t, server, tmux.MinimumConnectionVersion)
		return run(ctx, server)
	}
	if !exampletest.Borrow(t, runChecked) {
		exampletest.Server(t, runChecked)
	}
}
