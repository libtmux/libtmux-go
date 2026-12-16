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

func run(ctx context.Context) error {
	// docs:quickstart given:ctx context.Context
	return tmux.WithTempServer(
		ctx, tmux.ServerOptions{},
		func(ctx context.Context, server tmux.Server) error {
			req := tmux.NewSessionRequest{Name: "demo"}
			session, err := server.NewSession(ctx, req)
			if err != nil {
				return err
			}
			res, err := session.Run(
				ctx, "echo hello from tmux", tmux.RunOptions{},
			)
			if err != nil {
				return err
			}
			for _, line := range res.Lines {
				fmt.Println(line)
			}
			fmt.Println("exit status:", res.Status)
			return nil
		},
	)
	// docs:end
}
