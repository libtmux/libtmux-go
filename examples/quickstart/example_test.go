package main

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/libtmux/libtmux-go/examples/internal/exampletest"
	"github.com/libtmux/libtmux-go/tmux"
)

func TestMain(m *testing.M) {
	os.Exit(exampletest.Main(m, "go-quickstart"))
}

func TestQuickstart(t *testing.T) {
	if !exampletest.Borrow(t, runOnLoan) {
		exampletest.Program(t, run)
	}
}

func runOnLoan(ctx context.Context, server tmux.Server) (err error) {
	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "libtmux-arena-quickstart"},
	)
	if err != nil {
		return err
	}
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(
			context.WithoutCancel(ctx),
			time.Second,
		)
		defer cancel()
		err = errors.Join(err, session.Kill(cleanupCtx))
	}()
	return showGreeting(ctx, session)
}
