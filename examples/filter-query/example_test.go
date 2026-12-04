package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/libtmux/libtmux-go/examples/internal/exampletest"
	"github.com/libtmux/libtmux-go/tmux"
)

func TestMain(m *testing.M) {
	os.Exit(exampletest.Main(m, "go-filter-query"))
}

func TestFilterQuery(t *testing.T) {
	if !exampletest.Borrow(t, run, "live matches: 1", "active panes:") {
		exampletest.Server(t, run)
	}
}

func TestStandaloneFilterQuery(t *testing.T) {
	root, err := os.MkdirTemp("", "recover") //nolint:usetesting // Unix sockets need short paths.
	if err != nil {
		t.Fatal(err)
	}
	recovery, err := tmux.NewServer(tmux.ServerOptions{SocketPath: filepath.Join(root, "s")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := recovery.Kill(ctx); err != nil {
			t.Errorf("stop private tmux daemon through recovery socket: %v", err)
		}
	})

	var server tmux.Server
	if !t.Run("program", func(t *testing.T) {
		exampletest.ProgramPreservingNamedServer(t, "libtmux-filter-query", func(ctx context.Context) error {
			directory, err := os.MkdirTemp("", "left") //nolint:usetesting // Use the program's TMPDIR.
			if err != nil {
				return err
			}
			server, err = tmux.NewServer(tmux.ServerOptions{
				Binary:     recovery.Executable(),
				SocketPath: filepath.Join(directory, "s"), ConfigFile: os.DevNull,
			})
			if err != nil {
				return err
			}
			_, err = server.NewSession(ctx, tmux.NewSessionRequest{Name: "left", Command: "cat"})
			if err == nil {
				// Keep a link outside the subtest's directory for teardown.
				err = os.Link(server.SocketPath(), recovery.SocketPath())
			}
			if err != nil {
				cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer cancel()
				return errors.Join(err, server.Kill(cleanup))
			}
			return start()
		})
	}) {
		return
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := server.SessionByName(ctx, "left"); err != nil {
		t.Errorf("private socket became unreachable before suite cleanup: %v", err)
	}
}
