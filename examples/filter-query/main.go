// Command filter-query demonstrates snapshot predicates and live tmux filters.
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
	"github.com/libtmux/libtmux-go/tmuxq"
)

func main() {
	if err := start(); err != nil {
		log.Fatal(err)
	}
}

// start owns cleanup because log.Fatal skips deferred calls in main.
func start() (err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	directory, err := os.MkdirTemp("", "lt-filter-")
	if err != nil {
		return fmt.Errorf("create socket directory: %w", err)
	}
	socket := filepath.Join(directory, "s")
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketPath: socket,
		ConfigFile: os.DevNull,
	})
	if err != nil {
		return errors.Join(
			fmt.Errorf("configure tmux server: %w", err),
			os.RemoveAll(directory),
		)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(
			context.WithoutCancel(ctx), 30*time.Second,
		)
		defer cancel()
		stopErr := server.Kill(cleanup)
		if stopErr != nil && !errors.Is(stopErr, tmux.ErrNoServer) {
			err = errors.Join(
				err, fmt.Errorf("stop tmux on %s: %w", socket, stopErr),
			)
			return
		}
		err = errors.Join(err, os.RemoveAll(directory))
	}()
	return run(ctx, server)
}

// run accepts injected server state so tests can isolate the example.
func run(ctx context.Context, server tmux.Server) (err error) {
	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "libtmux-filter"},
	)
	defer func() {
		if session.ID() == "" {
			return
		}
		cleanupCtx, cleanupCancel := context.WithTimeout(
			context.WithoutCancel(ctx),
			30*time.Second,
		)
		defer cleanupCancel()
		err = errors.Join(err, session.Kill(cleanupCtx))
	}()
	if err != nil {
		return err
	}

	if err := list(ctx, server); err != nil {
		return err
	}

	// docs:query-in-go given:ctx context.Context; server tmux.Server
	snapshot, err := server.Snapshot(ctx)
	if err != nil {
		return err
	}
	active, err := tmuxq.Matching(snapshot.Panes(), tmux.PaneActiveIs(true))
	if err != nil {
		return err
	}
	fmt.Println("active panes:", len(active))
	// docs:end

	// docs:query-typed-in-go given:snapshot tmux.Snapshot
	filter := tmux.PaneFilter{
		Active:  new(true),
		Session: &tmux.SessionFilter{Name: new("libtmux-filter")},
	}
	panes, err := tmuxq.Matching(snapshot.Panes(), filter)
	if err != nil {
		return err
	}
	fmt.Println("typed panes:", len(panes))
	// docs:end

	// docs:query-in-tmux given:ctx context.Context; server tmux.Server
	live := tmux.FormatFilter("#{==:#{session_name},libtmux-filter}")
	sessions, err := server.SearchSessions(ctx, &live)
	if err != nil {
		return err
	}
	fmt.Println("live matches:", len(sessions))
	// docs:end
	return nil
}

// list prints what the server holds now.
func list(ctx context.Context, server tmux.Server) error {
	// docs:list-sessions given:ctx context.Context; server tmux.Server
	sessions, err := server.Sessions(ctx)
	if err != nil {
		return fmt.Errorf("list sessions: %w", err)
	}
	for _, session := range sessions {
		name, _ := session.Name()
		fmt.Println("session:", name)
	}
	// docs:end
	return nil
}
