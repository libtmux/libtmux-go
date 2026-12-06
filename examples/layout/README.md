# layout

Apply a horizontal layout to two panes and read back their widths.

## Running it

```console
$ go -C examples run ./layout
```

It prints:

<!-- docs:output examples/layout/output.txt -->

```text
pane 0: 40 columns
pane 1: 40 columns
```

<!-- docs:end -->

## The program

<!-- docs:file examples/layout/main.go -->

```go
// Command layout applies a horizontal layout and reads back the pane widths.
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
		Name: "work", WindowName: "editor", Width: 81,
	})
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	window, err := session.ResolveActiveWindow(ctx)
	if err != nil {
		return fmt.Errorf("find window: %w", err)
	}
	if _, err := window.SplitPane(ctx, tmux.SplitPaneRequest{}); err != nil {
		return fmt.Errorf("split window: %w", err)
	}
	layout := tmux.SelectLayoutRequest{Layout: "even-horizontal"}
	if err := window.SelectLayout(ctx, layout); err != nil {
		return fmt.Errorf("select layout: %w", err)
	}

	// Read back what tmux made, rather than trusting what was asked for.
	snapshot, err := server.Snapshot(ctx)
	if err != nil {
		return fmt.Errorf("read tmux: %w", err)
	}
	for _, pane := range snapshot.Panes() {
		width, _ := pane.Width()
		fmt.Printf("pane %d: %d columns\n", pane.Index(), width)
	}
	return nil
}
```

<!-- docs:end -->

## What to look at

After applying `even-horizontal`, the example reads both pane widths from a
fresh snapshot. It requests an 81-column window. Each pane occupies 40 columns,
with one column between them for the border.

## Running its test

```console
$ go -C examples test ./layout
```

The test compares what the program prints with [`output.txt`](output.txt).
