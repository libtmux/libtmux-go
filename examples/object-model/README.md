# object-model

The values tmux hands back are records: what tmux said when you asked, not live
handles that change underneath you.

## Running it

```console
$ go -C examples run ./object-model
```

It prints:

<!-- docs:output examples/object-model/output.txt -->

```text
held record: old
returned record: new
refreshed record: new
the record holds no windows
tmux reports windows: 1
session $999: not found
kill-window exit status: 1
```

<!-- docs:end -->

## The program

<!-- docs:file examples/object-model/main.go -->

```go
// Command object-model shows that the values tmux hands back are records.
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

func run(ctx context.Context) (err error) {
	directory, err := os.MkdirTemp("", "lt-object-")
	if err != nil {
		return fmt.Errorf("create socket directory: %w", err)
	}
	socket := filepath.Join(directory, "s")
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketPath: socket,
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
			context.WithoutCancel(ctx), 30*time.Second,
		)
		defer cancel()
		stopErr := server.Kill(cleanup)
		if stopErr != nil && !errors.Is(stopErr, tmux.ErrNoServer) {
			err = errors.Join(
				err, fmt.Errorf("stop tmux on %s: %w", socket, stopErr),
			)
			return
		}
		err = errors.Join(err, os.RemoveAll(directory))
	}()
	session, err := server.NewSession(ctx, tmux.NewSessionRequest{Name: "old"})
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}

	// Rename hands back the session as tmux now reports it. The record
	// already in hand keeps the name it had when tmux handed it over.
	renamed, err := session.Rename(ctx, "new")
	if err != nil {
		return fmt.Errorf("rename session: %w", err)
	}
	held, _ := session.Name()
	current, _ := renamed.Name()
	fmt.Println("held record:", held)
	fmt.Println("returned record:", current)

	// session was renamed above, so it still says "old". Refresh asks tmux
	// again and returns a replacement; session itself does not change.
	fresh, err := session.Refresh(ctx)
	if err != nil {
		return fmt.Errorf("refresh session: %w", err)
	}
	name, _ := fresh.Name()
	fmt.Println("refreshed record:", name)

	// Windows reads the record and takes no context. A session that came
	// from a call about the session carries no windows, and says so.
	if _, held := renamed.Windows(); !held {
		fmt.Println("the record holds no windows")
	}
	// SearchWindows asks tmux.
	windows, err := renamed.SearchWindows(ctx, nil)
	if err != nil {
		return fmt.Errorf("list windows: %w", err)
	}
	fmt.Println("tmux reports windows:", len(windows))

	// A lookup that finds nothing is an error a caller can test for.
	_, lookupErr := server.Session(ctx, tmux.SessionID("$999"))
	if errors.Is(lookupErr, tmux.ErrNotFound) {
		fmt.Println("session $999: not found")
	}

	// Cmd sends arguments you write yourself. A command tmux ran and
	// refused comes back as a result, with the error left nil.
	result, err := server.Cmd(ctx, "kill-window", "-t", "@999")
	if err != nil {
		return fmt.Errorf("reach tmux: %w", err)
	}
	fmt.Println("kill-window exit status:", result.ExitCode)
	return nil
}
```

<!-- docs:end -->

## What to look at

**A mutation returns the record it changed.** `Session.Rename` hands back the
session as tmux now reports it; the `session` already in hand still says `old`.
`Session.Refresh` asks again for a new one.

**Identity survives a rename.** Both records carry the same `SessionID`, which
tmux never reuses for the life of the server, so a command sent through either
one reaches the same session.

**The name says which kind of read it is.** `Session.Windows` takes no
context, because it reads the record. A session handed back by a call about
the session carries no windows and says so. `Session.SearchWindows` asks tmux.

**A missing target is an error you can test for.** `server.Session` with an ID
no session holds returns an error matching `tmux.ErrNotFound`, so "it is gone"
and "tmux could not be asked" are different checks.

**A command tmux refused is a result.** `Server.Cmd` errors only when tmux
cannot be reached or the arguments cannot be sent. A command that ran and
failed, such as `kill-window` on a missing window, returns its exit status.

## Running its test

```console
$ go -C examples test ./object-model
```

The test compares what the program prints with [`output.txt`](output.txt).
