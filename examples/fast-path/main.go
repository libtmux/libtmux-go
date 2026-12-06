// Command fast-path runs equivalent reads through a plain Server and an owned
// Connection, then shows their exact-capture boundary.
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

const searchesPerPath = 10

func main() {
	if err := start(); err != nil {
		log.Fatal(err)
	}
}

// start owns cleanup because log.Fatal skips deferred calls in main.
func start() (err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	directory, err := os.MkdirTemp("", "fast-path")
	if err != nil {
		return err
	}
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketPath: filepath.Join(directory, "tmux.sock"),
		ConfigFile: os.DevNull,
	})
	if err != nil {
		return errors.Join(
			fmt.Errorf("configure tmux server: %w", err),
			os.RemoveAll(directory),
		)
	}
	defer func() {
		killCtx, killCancel := context.WithTimeout(
			context.WithoutCancel(ctx),
			30*time.Second,
		)
		defer killCancel()
		if cleanup := server.Kill(
			killCtx,
		); cleanup != nil &&
			!errors.Is(cleanup, tmux.ErrNoServer) {
			err = errors.Join(
				err,
				fmt.Errorf(
					"stop tmux server at %q: %w",
					server.SocketPath(),
					cleanup,
				),
			)
			return
		}
		err = errors.Join(err, os.RemoveAll(directory))
	}()
	return run(ctx, server)
}

func run(ctx context.Context, server tmux.Server) (err error) {
	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "libtmux-fast-path"},
	)
	defer func() {
		if session.ID() == "" {
			return
		}
		cleanupCtx, cleanupCancel := context.WithTimeout(
			context.WithoutCancel(ctx),
			time.Second,
		)
		defer cleanupCancel()
		err = errors.Join(err, session.Kill(cleanupCtx))
	}()
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}

	if err := readWindows(ctx, session, searchesPerPath); err != nil {
		return err
	}
	fmt.Printf("process path: %d searches\n", searchesPerPath)

	// Keep the connection-bound record; the original still starts subprocesses.
	// docs:control-pool given:ctx context.Context; session tmux.Session
	connection, err := session.OpenControl(ctx, tmux.ConnectionOptions{})
	if err != nil {
		return fmt.Errorf("open control connection: %w", err)
	}
	defer func() { _ = connection.Close() }()
	connected := connection.Session()
	// docs:end

	if err := readWindows(ctx, connected, searchesPerPath); err != nil {
		return err
	}
	fmt.Printf("connection path: %d searches\n", searchesPerPath)

	// Arbitrary pane output can end a control frame. Exact printed capture
	// needs the original subprocess handle; file staging stays on the
	// connection.
	processPane, err := session.ResolveActivePane(ctx)
	if err != nil {
		return fmt.Errorf("resolve process pane: %w", err)
	}
	connectedPane, err := connected.ResolveActivePane(ctx)
	if err != nil {
		return fmt.Errorf("resolve connected pane: %w", err)
	}
	request := tmux.CapturePaneRequest{}
	_, err = connectedPane.Capture(ctx, request)
	if !errors.Is(err, tmux.ErrConnectionRequiresProcess) {
		if err == nil {
			const message = "connected printed capture unexpectedly succeeded"
			return errors.New(message)
		}
		return fmt.Errorf("refuse connected printed capture: %w", err)
	}
	directory, err := os.MkdirTemp("", "fast-path")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(directory) }()

	if _, err := processPane.Capture(ctx, request); err != nil {
		return fmt.Errorf("capture: %w", err)
	}

	if _, err := connectedPane.CaptureToFile(
		ctx, filepath.Join(directory, "pane.txt"), request,
	); err != nil {
		return fmt.Errorf("capture to file: %w", err)
	}
	fmt.Println("printed capture: process path")
	fmt.Println("file capture: connection path")
	return nil
}

func readWindows(ctx context.Context, session tmux.Session, count int) error {
	for range count {
		if _, err := session.SearchWindows(ctx, nil); err != nil {
			return fmt.Errorf("search windows: %w", err)
		}
	}
	return nil
}
