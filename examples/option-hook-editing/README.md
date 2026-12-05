# option-hook-editing

Options and hooks as typed accessors rather than strings.

Every tmux option and every hook has a generated accessor with the Go type the
option actually holds, so a wrong value is a compile error instead of a runtime
complaint from tmux.

## Running it

```console
$ go -C examples run ./option-hook-editing
```

Use an unused `libtmux-option-hook-editing` socket. The program sets the
global `status` option and `client-attached` hook. Those settings persist
when it connects to an existing server. It removes its own session and prints:

<!-- docs:output examples/option-hook-editing/output.txt -->

```text
mouse: true
@project: libtmux
client-attached hook present: true
```

<!-- docs:end -->

## The program

<!-- docs:file examples/option-hook-editing/main.go -->

```go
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

	// Use an unused name: the global status and hook outlive our session.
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

	if err := session.SetMouse(ctx, true); err != nil {
		return err
	}
	options, err := session.Options(ctx)
	if err != nil {
		return err
	}
	mouse, _ := options.Mouse().Get()
	fmt.Println("mouse:", mouse)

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
```

<!-- docs:end -->

## What to look at

**Scope follows the receiver.** `session.SetMouse` and `session.SetHook` write
to the session created here. To edit defaults for all sessions, use the
receiver returned by `server.GlobalSessionScope()`.

**A status line is a sparse array.** tmux indexes status format slots, and they
need not be contiguous — this sets 0 and 2 and leaves 1 alone. `NewSparseArray`
carries that shape instead of flattening it into a slice with a hole.

**Hooks read back typed too.** `Hooks()` returns accessors, so
`ClientAttached()` is a method rather than a map lookup on a string that might
be misspelled.

**Present, not just non-empty.** The accessor reports whether the hook is set
separately from what it is set to.

## Running its test

```console
$ go -C examples test ./option-hook-editing
```
