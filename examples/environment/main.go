// Command environment reads a session variable and discovers a pane.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/libtmux/libtmux-go/tmux"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	err := start(ctx)
	cancel()
	if err != nil {
		log.Fatal(err)
	}
}

func start(ctx context.Context) (err error) {
	directory, err := os.MkdirTemp("", "lt")
	if err != nil {
		return fmt.Errorf("create socket directory: %w", err)
	}
	socket := filepath.Join(directory, "s")
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketPath: socket,
		ConfigFile: os.DevNull,
	})
	if err != nil {
		return errors.Join(err, os.RemoveAll(directory))
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(
			context.WithoutCancel(ctx), 30*time.Second,
		)
		defer cancel()
		stopErr := server.Kill(cleanup)
		if stopErr != nil && !errors.Is(stopErr, tmux.ErrNoServer) {
			err = errors.Join(
				err, fmt.Errorf("stop tmux on %q: %w", socket, stopErr),
			)
			return
		}
		err = errors.Join(err, os.RemoveAll(directory))
	}()
	return run(ctx, server)
}

func run(ctx context.Context, server tmux.Server) (err error) {
	session, err := server.NewSession(
		ctx, tmux.NewSessionRequest{Name: "libtmux-environment"},
	)
	defer func() {
		if session.ID() == "" {
			return
		}
		cleanupCtx, cleanupCancel := context.WithTimeout(
			context.WithoutCancel(ctx), 30*time.Second,
		)
		defer cleanupCancel()
		err = errors.Join(err, session.Kill(cleanupCtx))
	}()
	if err != nil {
		return err
	}

	window, err := session.NewWindow(ctx, tmux.NewWindowRequest{
		Name: new("discovery"),
	})
	if err != nil {
		return err
	}
	name, _ := window.Name()
	fmt.Printf("window %q created at index %d\n", name, window.Index())
	pane, err := window.SplitPane(ctx, tmux.SplitPaneRequest{})
	if err != nil {
		return err
	}
	if err := session.SetEnvironment(
		ctx, "LIBTMUX_EXAMPLE", "ready", tmux.SetEnvironmentOptions{},
	); err != nil {
		return err
	}
	value, present, err := session.GetEnvironment(ctx, "LIBTMUX_EXAMPLE")
	if err != nil || !present {
		return errors.Join(
			err, errors.New("session environment value is absent"),
		)
	}

	selection, err := server.SocketSelection()
	if err != nil {
		return fmt.Errorf("resolve tmux socket path: %w", err)
	}
	environment := map[string]string{
		"TMUX":      fmt.Sprintf("%s,1,%s", selection.Path, session.ID()),
		"TMUX_PANE": pane.ID().String(),
	}
	discovered, err := tmux.PaneFromEnv(ctx, environment)
	if err != nil {
		return err
	}
	fmt.Println(value.Value, discovered.ID() == pane.ID())
	return nil
}
