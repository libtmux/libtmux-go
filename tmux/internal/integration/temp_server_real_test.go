//go:build aix || darwin || dragonfly || freebsd || illumos || linux || netbsd || openbsd || solaris

package integration

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"

	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmux/internal/hangguard"
)

func TestTempServerLifecycleAndConcurrentIsolation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), hangguard.Wait)
	defer cancel()

	// Explicit TempServer lifecycle: start a session, verify directory exists,
	// and confirm Close stops the daemon and removes the temporary directory.
	temp, err := tmux.NewTempServer(tmux.ServerOptions{})
	if err != nil {
		t.Fatalf("NewTempServer() error = %v", err)
	}
	if _, err := temp.Server().NewSession(ctx, tmux.NewSessionRequest{Name: "solo"}); err != nil {
		_ = temp.Close(ctx)
		t.Fatalf("NewSession() error = %v", err)
	}
	if _, err := os.Stat(temp.Dir()); err != nil {
		_ = temp.Close(ctx)
		t.Fatalf("Stat(%q) error = %v", temp.Dir(), err)
	}
	if err := temp.Close(ctx); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if _, err := os.Stat(temp.Dir()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Stat(%q) after Close() error = %v, want os.ErrNotExist", temp.Dir(), err)
	}

	// Two concurrent WithTempServer invocations get distinct isolated sockets;
	// closing the first leaves the second's session intact until it finishes.
	firstReady := make(chan struct{})
	secondClosed := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, 2)

	wg.Go(func() {
		errs <- tmux.WithTempServer(ctx, tmux.ServerOptions{}, func(runCtx context.Context, server tmux.Server) error {
			session, createErr := server.NewSession(runCtx, tmux.NewSessionRequest{Name: "alpha"})
			if createErr != nil {
				close(firstReady)
				return createErr
			}
			close(firstReady)
			<-secondClosed
			sessions, listErr := server.Sessions(runCtx)
			if listErr != nil {
				return listErr
			}
			if len(sessions) != 1 || sessions[0].ID() != session.ID() {
				return errors.New("concurrent server lost its own session after peer exited")
			}
			return nil
		})
	})

	wg.Go(func() {
		defer close(secondClosed)
		<-firstReady
		errs <- tmux.WithTempServer(ctx, tmux.ServerOptions{}, func(runCtx context.Context, server tmux.Server) error {
			_, createErr := server.NewSession(runCtx, tmux.NewSessionRequest{Name: "beta"})
			return createErr
		})
	})

	wg.Wait()
	close(errs)
	for runErr := range errs {
		if runErr != nil {
			t.Fatalf("concurrent WithTempServer error = %v", runErr)
		}
	}
}
