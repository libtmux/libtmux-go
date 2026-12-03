# Move a window

Move a window between sessions and confirm its index at the destination.
The program needs tmux 3.3a or newer and owns its socket.

```console
$ go -C examples run ./window-move
```

<!-- docs:output examples/window-move/output.txt -->

```text
window "review" is at destination:3
window ID retained: true
```

<!-- docs:end -->

<!-- docs:file examples/window-move/main.go -->

```go
// Command window-move moves a window to another session at a chosen index.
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
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	err := run(ctx)
	cancel()
	if err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) (err error) {
	directory, err := os.MkdirTemp("", "lt")
	if err != nil {
		return fmt.Errorf("create socket directory: %w", err)
	}
	socket := filepath.Join(directory, "s")
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketPath: socket,
		ConfigFile: os.DevNull,
	})
	if err != nil {
		return errors.Join(err, os.RemoveAll(directory))
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(
			context.WithoutCancel(ctx), 30*time.Second,
		)
		defer cancel()
		stopErr := server.Kill(cleanup)
		if stopErr != nil && !errors.Is(stopErr, tmux.ErrNoServer) {
			err = errors.Join(
				err, fmt.Errorf("stop tmux on %q: %w", socket, stopErr),
			)
			return
		}
		err = errors.Join(err, os.RemoveAll(directory))
	}()

	source, err := server.NewSession(ctx, tmux.NewSessionRequest{
		Name: "source",
	})
	if err != nil {
		return fmt.Errorf("create source session: %w", err)
	}
	destination, err := server.NewSession(ctx, tmux.NewSessionRequest{
		Name: "destination",
	})
	if err != nil {
		return fmt.Errorf("create destination session: %w", err)
	}
	window, err := source.NewWindow(ctx, tmux.NewWindowRequest{
		Name: new("review"),
	})
	if err != nil {
		return fmt.Errorf("create review window: %w", err)
	}
	moved, err := window.Move(ctx, tmux.MoveWindowRequest{
		TargetSession: destination.ID(), TargetIndex: new(3), NoSelect: true,
	})
	if err != nil {
		return fmt.Errorf("move review window: %w", err)
	}
	snapshot, err := server.Snapshot(ctx)
	if err != nil {
		return fmt.Errorf("read moved window: %w", err)
	}
	live, err := snapshot.WindowByID(window.ID())
	if err != nil {
		return fmt.Errorf("find moved window: %w", err)
	}
	name, _ := live.Name()
	sessionName, _ := destination.Name()
	sameID := window.ID() == moved.ID() && moved.ID() == live.ID()
	if name != "review" || live.Index() != 3 ||
		live.SessionID() != destination.ID() || !sameID {
		return fmt.Errorf(
			"move returned window %q in session %s at index %d "+
				"with preserved ID %t",
			name, live.SessionID(), live.Index(), sameID,
		)
	}
	fmt.Printf("window %q is at %s:%d\n", name, sessionName, live.Index())
	fmt.Println("window ID retained:", sameID)
	return nil
}
```

<!-- docs:end -->

```console
$ go -C examples test ./window-move
```

[All examples](../README.md)
