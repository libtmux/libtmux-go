# Rename a window

Rename a window, then read its new name and confirm its ID.
The program needs tmux 3.3a or newer and owns its socket.

```console
$ go -C examples run ./window-rename
```

<!-- docs:output examples/window-rename/output.txt -->

```text
window "staging" is now "review"
window ID retained: true
```

<!-- docs:end -->

<!-- docs:file examples/window-rename/main.go -->

```go
// Command window-rename renames a window and reads back its stable identity.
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

	session, err := server.NewSession(ctx, tmux.NewSessionRequest{
		Name: "work", WindowName: "staging",
	})
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	original, err := session.ResolveActiveWindow(ctx)
	if err != nil {
		return fmt.Errorf("find staging window: %w", err)
	}
	renamed, err := original.Rename(ctx, "review")
	if err != nil {
		return fmt.Errorf("rename window: %w", err)
	}
	live, err := session.ResolveActiveWindow(ctx)
	if err != nil {
		return fmt.Errorf("read renamed window: %w", err)
	}
	previousName, _ := original.Name()
	name, _ := live.Name()
	sameID := original.ID() == renamed.ID() && renamed.ID() == live.ID()
	if previousName != "staging" || name != "review" || !sameID {
		return fmt.Errorf(
			"rename returned %q from %q with preserved ID %t",
			name, previousName, sameID,
		)
	}
	fmt.Printf("window %q is now %q\n", previousName, name)
	fmt.Println("window ID retained:", sameID)
	return nil
}
```

<!-- docs:end -->

```console
$ go -C examples test ./window-rename
```

[All examples](../README.md)
