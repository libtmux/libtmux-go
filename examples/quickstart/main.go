// Command quickstart runs a command in tmux and prints what it showed.
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/libtmux/libtmux-go/tmux"
)

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func showGreeting(ctx context.Context, session tmux.Session) error {
	// The command runs in a window of its own, with a terminal.
	result, err := session.Run(ctx, "echo hello from tmux", tmux.RunOptions{})
	if err != nil {
		return fmt.Errorf("run command: %w", err)
	}
	for _, line := range result.Lines {
		fmt.Println(line)
	}
	fmt.Println("exit status:", result.Status)
	return nil
}

func run(ctx context.Context) error {
	return tmux.WithTempServer(
		ctx,
		tmux.ServerOptions{},
		func(ctx context.Context, server tmux.Server) error {
			req := tmux.NewSessionRequest{Name: "demo"}
			session, err := server.NewSession(ctx, req)
			if err != nil {
				return fmt.Errorf("create session: %w", err)
			}
			return showGreeting(ctx, session)
		},
	)
}
