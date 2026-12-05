// Command option-hook-editing demonstrates typed option and hook updates.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/libtmux/libtmux-go/tmux"
)

func main() {
	if err := start(); err != nil {
		log.Fatal(err)
	}
}

// start owns cleanup because log.Fatal skips deferred calls in main.
func start() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Choose an unused socket name: cleanup kills the server selected here.
	// The empty config keeps personal settings out of a new server.
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketName: "libtmux-option-hook-editing",
		ConfigFile: os.DevNull,
	})
	if err != nil {
		return fmt.Errorf("configure tmux server: %w", err)
	}
	return run(ctx, server)
}

// run accepts injected server state so tests can isolate the example.
func run(ctx context.Context, server tmux.Server) (err error) {
	session, err := server.NewSession(
		ctx,
		tmux.NewSessionRequest{Name: "libtmux-options"},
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

	// docs:options given:ctx context.Context; session tmux.Session
	if err := session.SetMouse(ctx, true); err != nil {
		return err
	}
	options, err := session.Options(ctx)
	if err != nil {
		return err
	}
	mouse, _ := options.Mouse().Get()
	fmt.Println("mouse:", mouse)
	// docs:end

	// docs:raw-option given:ctx context.Context; session tmux.Session
	// An option this package has no accessor for, such as one a plugin
	// defines, goes by its tmux name. tmux keeps user options under "@".
	settings := tmux.SetOptionOptions{}
	if err := session.SetOption(
		ctx,
		"@project",
		"libtmux",
		settings,
	); err != nil {
		return err
	}
	project, _, err := session.RawOption(ctx, "@project")
	if err != nil {
		return err
	}
	fmt.Println("@project:", project)
	// docs:end
	status, err := tmux.NewSparseArray(
		tmux.SparseEntry[string]{
			Index: 0,
			Value: "#[align=left]#{session_name}",
		},
		tmux.SparseEntry[string]{
			Index: 2,
			Value: "#[align=right]#{window_name}",
		},
	)
	if err != nil {
		return err
	}
	if _, err := session.SetStatusFormat(ctx, status); err != nil {
		return err
	}

	if err := session.SetStatus(ctx, tmux.StatusOn); err != nil {
		return err
	}
	if err := session.SetHook(
		ctx,
		"client-attached",
		"display-message 'client attached'",
	); err != nil {
		return err
	}
	hooks, err := session.Hooks(ctx)
	if err != nil {
		return err
	}
	_, present := hooks.ClientAttached().Get()
	fmt.Println("client-attached hook present:", present)
	return nil
}
