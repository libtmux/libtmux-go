// Command run-to-completion runs a program in a tmux pane and reads its exit
// status and screen back, the way os/exec would if the program had a terminal.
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

	directory, err := os.MkdirTemp("", "lt-run-")
	if err != nil {
		return fmt.Errorf("create socket directory: %w", err)
	}
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketPath: filepath.Join(directory, "s"),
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
			context.WithoutCancel(ctx),
			time.Second,
		)
		defer cancel()
		if killErr := server.Kill(
			cleanup,
		); killErr != nil &&
			!errors.Is(killErr, tmux.ErrNoServer) {
			err = errors.Join(
				err,
				fmt.Errorf("stop tmux on %s: %w", server.SocketPath(), killErr),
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
		tmux.NewSessionRequest{Name: "libtmux-run"},
	)
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(
			context.WithoutCancel(ctx),
			30*time.Second,
		)
		defer cleanupCancel()
		err = errors.Join(err, session.Kill(cleanupCtx))
	}()

	// docs:run-to-completion given:ctx context.Context; session tmux.Session
	// The command runs with a terminal, so test -t holds where a pipe fails.
	command := "test -t 1 && echo stdout is a terminal; exit 3"
	result, err := session.Run(ctx, command, tmux.RunOptions{})
	if err != nil {
		return fmt.Errorf("run command: %w", err)
	}
	for _, line := range result.Lines {
		fmt.Println("screen:", line)
	}
	fmt.Println("exited", result.Status)
	// docs:end

	// docs:run-streaming given:ctx context.Context; session tmux.Session
	// Start returns while the command is still running, so its output can be
	// followed and it can be stopped from another goroutine. The stream begins
	// where StreamTo opens it, so this command waits before its first line;
	// result.Lines holds the screen either way.
	running, err := session.Start(
		ctx,
		"sleep 1; seq 1 3; sleep 30",
		tmux.RunOptions{},
	)
	if err != nil {
		return fmt.Errorf("start command: %w", err)
	}
	stopped := make(chan error, 1)
	go func() {
		time.Sleep(2 * time.Second)
		stopped <- running.Kill(ctx)
	}()
	streamed, err := running.StreamTo(ctx, os.Stdout)
	if err != nil {
		return fmt.Errorf("stream command: %w", err)
	}
	if err := <-stopped; err != nil {
		return fmt.Errorf("stop command: %w", err)
	}
	fmt.Println("stopped:", streamed.Signal)
	// docs:end
	return nil
}
