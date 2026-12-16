// Command control-mode-subscribe watches a persistent tmux control client
// receive changes without polling.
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
	if err := start(); err != nil {
		log.Fatal(err)
	}
}

// start owns cleanup because log.Fatal skips deferred calls in main.
func start() (err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	directory, err := os.MkdirTemp("", "lt-watch-")
	if err != nil {
		return fmt.Errorf("create socket directory: %w", err)
	}
	socket := filepath.Join(directory, "s")
	// The empty config keeps personal settings out of a new server.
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
		cleanup, stopCancel := context.WithTimeout(
			context.WithoutCancel(ctx), 30*time.Second,
		)
		defer stopCancel()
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

func run(ctx context.Context, server tmux.Server) (err error) {
	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "libtmux-control"},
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
		return fmt.Errorf("create session: %w", err)
	}

	// docs:watching given:ctx context.Context; session tmux.Session
	stream, err := session.OpenNotifications(ctx, tmux.NotificationOptions{})
	if err != nil {
		return fmt.Errorf("open notification stream: %w", err)
	}
	defer func() { err = errors.Join(err, stream.Close()) }()

	// Rename after subscribing; notifications do not include earlier changes.
	if _, err := session.Rename(ctx, "control-example"); err != nil {
		return fmt.Errorf("rename session: %w", err)
	}

	for {
		notification, err := stream.Next(ctx)
		if err != nil {
			return fmt.Errorf("read notification: %w", err)
		}
		fmt.Printf("notification: %s\n", notification.Kind())
		if notification.Kind() == tmux.ControlNotificationSessionRenamed {
			fmt.Println("heard the rename")
			break
		}
	}
	// docs:end

	// docs:subscribing given:ctx context.Context; session tmux.Session; stream *tmux.NotificationStream
	// A subscription is a format tmux evaluates for you: it reports the value
	// when it first looks, about a second later, and then each time it changes.
	if err := stream.Subscribe(ctx, tmux.SubscriptionRequest{
		Name: "windows", Format: "#{session_windows}",
	}); err != nil {
		return fmt.Errorf("subscribe: %w", err)
	}
	if _, err := session.NewWindow(ctx, tmux.NewWindowRequest{}); err != nil {
		return fmt.Errorf("open window: %w", err)
	}
	for {
		notification, err := stream.Next(ctx)
		if err != nil {
			return fmt.Errorf("read notification: %w", err)
		}
		change, ok := notification.Subscription()
		if ok && change.Value == "2" {
			fmt.Println("session has", change.Value, "windows")
			return nil
		}
	}
	// docs:end
}
