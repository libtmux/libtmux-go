# quickstart

Run a command in tmux and print what its terminal showed. Start here: it is the
shortest program that does something you can see.

## Running it

```console
$ go -C examples run ./quickstart
```

It prints:

<!-- docs:output examples/quickstart/output.txt -->

```text
hello from tmux
exit status: 0
```

<!-- docs:end -->

## The program

<!-- docs:file examples/quickstart/main.go -->

```go
// Command quickstart runs a command in tmux and prints what it showed.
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

func run(ctx context.Context) (err error) {
	directory, err := os.MkdirTemp("", "libtmux-quickstart-")
	if err != nil {
		return fmt.Errorf("create socket directory: %w", err)
	}

	socket := filepath.Join(directory, "tmux.sock")
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketPath: socket,
		ConfigFile: os.DevNull,
	})
	if err != nil {
		return errors.Join(
			fmt.Errorf("configure tmux: %w", err), os.RemoveAll(directory),
		)
	}
	// Cleanup runs even when ctx is the reason the program is leaving.
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(
			context.WithoutCancel(ctx),
			30*time.Second,
		)
		defer cancel()
		stopErr := server.Kill(cleanupCtx)
		if stopErr != nil && !errors.Is(stopErr, tmux.ErrNoServer) {
			err = errors.Join(
				err, fmt.Errorf("stop tmux on %q: %w", socket, stopErr),
			)
			return
		}
		err = errors.Join(err, os.RemoveAll(directory))
	}()

	session, err := server.NewSession(ctx, tmux.NewSessionRequest{Name: "demo"})
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}

	return showGreeting(ctx, session)
}
```

<!-- docs:end -->

## What to look at

**`Session.Run` is `os/exec` for a terminal program.** It runs the command in a
window with a tty and returns its exit status and the screen tmux rendered. A
nonzero status is a result, not an error; see [`run-to-completion`](../run-to-completion).

**The server is the program's own.** Its `SocketPath` is in a directory from
`os.MkdirTemp`. `ConfigFile: os.DevNull` keeps personal configuration out, and
`NewServer` starts nothing.

**Cleanup outlives the context.** The deferred `server.Kill` takes
`context.WithoutCancel(ctx)`, so it runs even when a deadline or cancellation
ends the program. Cleanup removes the directory once the server stops. If
shutdown fails, it keeps the directory and reports the socket path. `main`
calls `run` because `log.Fatal` skips deferred calls.

## Running its test

[`example_test.go`](example_test.go) runs the program on a socket directory of
its own and compares what it prints with [`output.txt`](output.txt):

```console
$ go -C examples test ./quickstart
```
