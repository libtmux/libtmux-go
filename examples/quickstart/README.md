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
```

<!-- docs:end -->

## What to look at

**`Session.Run` is `os/exec` for a terminal program.** It runs the command in a
window with a tty and returns its exit status and the screen tmux rendered. A
nonzero status is a result, not an error; see [`run-to-completion`](../run-to-completion).

**The server is the program's own.** `tmux.WithTempServer` allocates a temporary
socket directory, defaults `ConfigFile` to `os.DevNull`, and starts nothing
before the callback runs.

**Cleanup outlives the context.** When the callback returns, `TempServer.Close`
stops the daemon with `context.WithoutCancel(ctx)`, so cleanup runs even when a
deadline or cancellation ends the program. It removes the directory once the
server stops, or keeps the directory and reports the socket path if shutdown
fails. `main` calls `run` because `log.Fatal` skips deferred calls.

## Running its test

[`example_test.go`](example_test.go) runs the program on a socket directory of
its own and compares what it prints with [`output.txt`](output.txt):

```console
$ go -C examples test ./quickstart
```
