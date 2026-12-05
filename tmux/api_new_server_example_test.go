package tmux_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/libtmux/libtmux-go/tmux"
)

// Construct a server handle for a private socket and check that construction
// does not start tmux. Creating the first session starts the daemon.
// The temporary server is stopped even when an operation fails.
func ExampleNewServer_complete() {
	run := func() (runErr error) {
		const waitBudget = 60 * time.Second
		directory, err := os.MkdirTemp("", "libtmux-go-api-")
		if err != nil {
			return fmt.Errorf("create socket directory: %w", err)
		}
		server, err := tmux.NewServer(tmux.ServerOptions{
			SocketPath: filepath.Join(directory, "tmux.sock"),
			ConfigFile: "/dev/null",
		})
		if err != nil {
			return errors.Join(err, os.RemoveAll(directory))
		}
		defer func() {
			// Cleanup has its own deadline because the operation may have
			// timed out.
			cleanup, cancel := context.WithTimeout(
				context.Background(),
				waitBudget,
			)
			defer cancel()
			err := server.Kill(cleanup)
			if err != nil && !errors.Is(err, tmux.ErrNoServer) {
				stopErr := fmt.Errorf("stop server at %s: %w", directory, err)
				runErr = errors.Join(runErr, stopErr)
				return
			}
			runErr = errors.Join(runErr, os.RemoveAll(directory))
		}()
		ctx, cancel := context.WithTimeout(
			context.Background(),
			waitBudget,
		)
		defer cancel()
		if err := server.CheckAlive(ctx); !errors.Is(err, tmux.ErrNoServer) {
			return errors.Join(
				errors.New("expected no daemon before session creation"),
				err,
			)
		}
		fmt.Println("construction started tmux: false")
		_, err = server.NewSession(ctx, tmux.NewSessionRequest{
			Name:       "work",
			WindowName: "editor",
			Command:    "cat",
			Width:      100,
			Height:     30,
		})
		if err != nil {
			return fmt.Errorf("create session: %w", err)
		}
		if err := server.CheckAlive(ctx); err != nil {
			return fmt.Errorf("check created server: %w", err)
		}
		fmt.Println("session started tmux: true")
		return nil
	}
	if err := run(); err != nil {
		panic(err)
	}
	// Output:
	// construction started tmux: false
	// session started tmux: true
}
