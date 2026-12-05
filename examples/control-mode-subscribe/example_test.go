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
	os.Exit(exampletest.Main(m, "go-control-mode-subscribe"))
}

func TestControlModeSubscribe(t *testing.T) {
	runChecked := func(ctx context.Context, server tmux.Server) error {
		tmuxtest.RequireVersion(ctx, t, server, tmux.MinimumConnectionVersion)
		return run(ctx, server)
	}
	if !exampletest.Borrow(
		t,
		runChecked,
		"heard the rename",
		"session has 2 windows",
		"notification:",
	) {
		exampletest.Server(t, runChecked)
	}
}
