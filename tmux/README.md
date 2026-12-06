<!-- libtmux-logo -->
<div align="center">
  <picture>
    <source srcset="assets/logo.svg" type="image/svg+xml">
    <img src="assets/logo.png" width="128" height="128" alt="libtmux for Go">
  </picture>
</div>
<!-- /libtmux-logo -->

<div align="center">

# tmux

The library. A typed, context-aware tmux API with no third-party Go
dependencies. tmux is required at runtime.

[![Go Reference](https://pkg.go.dev/badge/github.com/libtmux/libtmux-go/tmux.svg)](https://pkg.go.dev/github.com/libtmux/libtmux-go/tmux)
[![libtmux.org](https://img.shields.io/badge/docs-libtmux.org-0b7285)](https://libtmux.org/en/go/)

</div>

Add it to your module:

```console
$ go get github.com/libtmux/libtmux-go/tmux@latest
```

Releases are numbered `0.1.N`. The API is not settled: any release may change
or remove exported identifiers, and the [changelog](../CHANGELOG.md) marks each
break. Pin an exact version to avoid one.

**Contents** — [Quick start](#quick-start) · [Records](#records) ·
[Method names](#method-names) · [Options and hooks](#options-and-hooks) ·
[Errors](#errors) · [Packages](#packages) ·
[What it leaves out](#what-it-leaves-out) ·
[Support and status](#support-and-status) · [See also](#see-also)

New here? The [top-level README](../README.md) opens with a program that runs
a command in tmux and prints what it showed. This page is about how the
library is shaped.

## Quick start

This program applies an even horizontal layout, then reads back the width of
each pane.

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

To run it, save it as `main.go` in an empty directory, with tmux 3.3a or newer
on `PATH`:

```console
$ go mod init demo && \
    go get github.com/libtmux/libtmux-go/tmux@latest && \
    go run .
```

It prints:

<!-- docs:output examples/layout/output.txt -->

```text
pane 0: 40 columns
pane 1: 40 columns
```

<!-- docs:end -->

### [`tmux.NewServer`][tmux-newserver]: choose which tmux to reach

<!-- docs:private-server -->

```go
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
```

<!-- docs:end -->

[`NewServer`][tmux-newserver] checks its configuration and starts nothing.

- With no [`SocketName`][tmux-serveroptions-socketname] or
  [`SocketPath`][tmux-serveroptions-socketpath], it uses the socket in
  `LIBTMUX_SOCKET_PATH`, else the name in `LIBTMUX_SOCKET`. With neither set it
  reaches the server your own `tmux` command does.
- With no [`ConfigFile`][tmux-serveroptions-configfile], tmux reads your
  configuration.

The layout example puts its socket in a new temporary directory. It passes
`os.DevNull` so personal configuration cannot change the result.

## Records

A [`Server`][tmux-server] reaches one tmux server and holds
[`Session`][tmux-session], [`Window`][tmux-window] and [`Pane`][tmux-pane]
values. Each is a record: what tmux said when you asked. This program shows it:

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

Save it as `main.go` and run it as the quick start does, or run
[`../examples/object-model`](../examples/object-model) from a clone. It prints:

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

The blocks below and under Errors are fragments of it. A block that starts with
`// Given:` is the body of a function that returns an error, with the values
that line names already in hand.

### [`Session.Rename`][tmux-session-rename]: a change returns a new record

<!-- docs:records -->

```go
// Given: ctx context.Context; session tmux.Session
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
```

<!-- docs:end -->

<!-- docs:checked examples/object-model/output.txt -->
The session was created as `old`, so this prints `held record: old` and then
`returned record: new`.
<!-- docs:end -->

A method that changes which object you hold, or what it looks like, returns a
new record. [`Session.Refresh`][tmux-session-refresh] and its window and pane
counterparts ask tmux again.

### [`Session.Windows`][tmux-session-windows]: read what the record holds

The name says which kind of read you are making. `Windows` takes no context,
because it reads the record and never asks tmux.

Its second result reports whether the record holds any windows at all, and a
session handed back by `Rename` holds none.
[`Session.SearchWindows`][tmux-session-searchwindows] asks tmux:

<!-- docs:record-reads -->

```go
// Given: ctx context.Context; renamed tmux.Session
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
```

<!-- docs:end -->

<!-- docs:checked examples/object-model/output.txt -->
This prints `the record holds no windows`, then `tmux reports windows: 1`.
<!-- docs:end -->

A record holds its windows when it came from a read of everything, which is
what [`Server.Snapshot`][tmux-server-snapshot] returns.

## Method names

These rules cover most of the surface, so a tmux command usually leads to its
Go method without a search.

**The name drops the receiver's noun**, because the receiver already carries
it:

| tmux | Go |
| --- | --- |
| `kill-pane` | [`Pane.Kill`][tmux-pane-kill] |
| `rename-session` | [`Session.Rename`][tmux-session-rename] |
| `link-window` | [`Window.Link`][tmux-window-link] |
| `split-window` | [`Window.SplitPane`][tmux-window-splitpane] |

A noun naming a *different* object always stays, which is why
[`Session.NewWindow`][tmux-session-newwindow] and
[`Window.SplitPane`][tmux-window-splitpane] keep theirs.

**The parameters say what is required:**

- Only a context, when the receiver names everything
  ([`Window.Kill`][tmux-window-kill]).
- Typed values, when all are required
  ([`Session.Rename`][tmux-session-rename]).
- A request value, when any is optional
  ([`Pane.Capture`][tmux-pane-capture]).

**The result says what changed.** A method hands back a new record, read from
tmux after the change, when the command changes which object you are holding
or what it looks like. Everything else returns only an error.

## Options and hooks

### [`Session.SetMouse`][tmux-session-setmouse]: set an option, then read it back

Every tmux option and hook has a [typed accessor][topic-options-and-hooks]. The
tmux name maps to the Go name by one rule, given under "Naming and call shapes"
in the [package documentation][tmux-package].

A setter returns only an error, because an option is not part of the record you
hold. Read it back through [`Session.Options`][tmux-session-options]. This
program sets options and a hook, then reads them back:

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

Save it as `main.go` and run it as the quick start does, or run
[`../examples/option-hook-editing`](../examples/option-hook-editing) from a
clone. It prints:

<!-- docs:output examples/option-hook-editing/output.txt -->

```text
mouse: true
@project: libtmux
client-attached hook present: true
```

<!-- docs:end -->

This block is a fragment of it:

<!-- docs:options -->

```go
// Given: ctx context.Context; session tmux.Session
if err := session.SetMouse(ctx, true); err != nil {
	return err
}
options, err := session.Options(ctx)
if err != nil {
	return err
}
mouse, _ := options.Mouse().Get()
fmt.Println("mouse:", mouse)
```

<!-- docs:end -->

<!-- docs:checked examples/option-hook-editing/output.txt -->
This prints `mouse: true`.
<!-- docs:end -->

### [`Session.SetOption`][tmux-session-setoption]: an option by its tmux name

For an option tmux has and this package has no accessor for, `SetOption` and
[`Session.RawOption`][tmux-session-rawoption] take the name and the value as
strings:

<!-- docs:raw-option -->

```go
// Given: ctx context.Context; session tmux.Session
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
```

<!-- docs:end -->

<!-- docs:checked examples/option-hook-editing/output.txt -->
This prints `@project: libtmux`.
<!-- docs:end -->

Both blocks come from that program, which sets a hook the same way.

## Errors

### [`tmux.ErrNotFound`][tmux-errnotfound]: a lookup that found nothing

Failures are [classified by what tmux refused][topic-errors], so a missing
target and a misspelled option are different checks:

<!-- docs:not-found -->

```go
// Given: ctx context.Context; server tmux.Server
// A lookup that finds nothing is an error a caller can test for.
_, lookupErr := server.Session(ctx, tmux.SessionID("$999"))
if errors.Is(lookupErr, tmux.ErrNotFound) {
	fmt.Println("session $999: not found")
}
```

<!-- docs:end -->

<!-- docs:checked examples/object-model/output.txt -->
This prints `session $999: not found`.
<!-- docs:end -->

### [`Server.Cmd`][tmux-server-cmd]: a failed command is a result

`Cmd` runs tmux arguments you write yourself. A command that ran and failed is
a result, its status in [`CommandResult.ExitCode`][tmux-commandresult-exitcode].
An unreachable tmux, or arguments refused before sending, are Go errors.

<!-- docs:cmd-result -->

```go
// Given: ctx context.Context; server tmux.Server
// Cmd sends arguments you write yourself. A command tmux ran and
// refused comes back as a result, with the error left nil.
result, err := server.Cmd(ctx, "kill-window", "-t", "@999")
if err != nil {
	return fmt.Errorf("reach tmux: %w", err)
}
fmt.Println("kill-window exit status:", result.ExitCode)
```

<!-- docs:end -->

<!-- docs:checked examples/object-model/output.txt -->
No window has that id, so this prints `kill-window exit status: 1`.
<!-- docs:end -->

## Packages

| Package | Source | Reference | What it is |
| --- | --- | --- | --- |
| `tmux` | [`tmux/`](https://github.com/libtmux/libtmux-go/tree/master/tmux) | [pkg.go.dev](https://pkg.go.dev/github.com/libtmux/libtmux-go/tmux) | The library. Sessions, windows, panes, options, hooks, formats, filters, snapshots, plans. |
| `tmuxtest` | [`tmux/tmuxtest/`](https://github.com/libtmux/libtmux-go/tree/master/tmux/tmuxtest) | [pkg.go.dev](https://pkg.go.dev/github.com/libtmux/libtmux-go/tmux/tmuxtest) | Run your program in a real tmux and assert on what it drew. |
| `tmuxq` | [`tmuxq/`](https://github.com/libtmux/libtmux-go/tree/master/tmuxq) | [pkg.go.dev](https://pkg.go.dev/github.com/libtmux/libtmux-go/tmuxq) | Model-free generic helpers for slices and `iter.Seq`. |
| `workspace` | [`workspace/`](https://github.com/libtmux/libtmux-go/tree/master/workspace) | [pkg.go.dev](https://pkg.go.dev/github.com/libtmux/libtmux-go/workspace) | A module of its own. Loads tmuxp-style YAML workspaces and builds them, with a CLI. |
| `mcp` | [`mcp/`](https://github.com/libtmux/libtmux-go/tree/master/mcp) | [pkg.go.dev](https://pkg.go.dev/github.com/libtmux/libtmux-go/mcp) | A module of its own. A tmux server for AI agents, over the Model Context Protocol. |

### [`tmux`](https://github.com/libtmux/libtmux-go/tree/master/tmux): this package

Sessions, windows, panes, options, hooks, formats, filters, snapshots and
plans, with nothing outside the standard library.

Reference: [pkg.go.dev](https://pkg.go.dev/github.com/libtmux/libtmux-go/tmux),
[libtmux.org](https://libtmux.org/en/go/latest/reference/). Changelog:
[`CHANGELOG.md`](../CHANGELOG.md).

[`Session.RunProgram`][tmux-session-runprogram] runs an executable and literal
arguments in a terminal window on tmux 3.8. Query
[`Server.Capability`][tmux-server-capability] for `program-lifetime` first.
[`Session.Run`][tmux-session-run] takes shell commands on tmux 3.3a or newer.
A nonzero program exit status arrives in the result:

<!-- docs:run-to-completion -->

```go
// Given: ctx context.Context; session tmux.Session
// The command runs with a terminal, so test -t holds where a pipe fails.
command := "test -t 1 && echo stdout is a terminal; exit 3"
arguments := []string{"-c", command}
result, err := session.RunProgram(ctx, "sh", arguments, tmux.RunOptions{})
if err != nil {
	return fmt.Errorf("run command: %w", err)
}
for _, line := range result.Lines {
	fmt.Println("screen:", line)
}
fmt.Println("exited", result.Status)
```

<!-- docs:end -->

<!-- docs:checked examples/run-to-completion/output.txt -->
This prints `screen: stdout is a terminal`, then `exited 3`.
<!-- docs:end -->

[`Pane.WaitForText`][tmux-pane-waitfortext] waits for text on a pane's visible
screen by polling, on every supported release:

- A pane or server that ends first returns a
  [`PaneEndedError`][tmux-paneendederror], and the `PaneTextWait` holds the text
  read so far.
- The wait is level-triggered: text already on screen matches, and so does a
  shell's echo of a typed command, so wait for what the command prints.
- [`PaneObservation.WaitFor`][tmux-paneobservation-waitfor] needs tmux 3.7 and
  reports only output after its baseline.

More: [the contract](docs/contracts.md#waiting-for-pane-text).

### [`tmuxq`](https://github.com/libtmux/libtmux-go/tree/master/tmuxq): filters for any slice

Helpers that find records in a slice or an `iter.Seq`, whether your own or the
ones `tmux` returns.

Reference: [pkg.go.dev](https://pkg.go.dev/github.com/libtmux/libtmux-go/tmuxq),
[libtmux.org](https://libtmux.org/en/go/latest/reference/). Changelog:
[`CHANGELOG.md`](../CHANGELOG.md).

[`tmuxq.Where`][tmuxq-where] keeps what a function accepts, and
[`tmuxq.First`][tmuxq-first] returns the first match. This needs no tmux:

<!-- docs:tmuxq-slice -->

```go
type task struct {
	name string
	done bool
}
tasks := []task{{"build", true}, {"test", false}, {"deploy", false}}
open := func(t *task) bool { return !t.done }

for _, t := range tmuxq.Where(tasks, open) {
	fmt.Println("open:", t.name)
}
first, _ := tmuxq.First(tasks, open)
fmt.Println("first open:", first.name)
```

<!-- docs:end -->

<!-- docs:checked examples/any-slice/output.txt -->
This prints `open: test` and `open: deploy`, then `first open: test`.
<!-- docs:end -->

### [`tmuxtest`](https://github.com/libtmux/libtmux-go/tree/master/tmux/tmuxtest): a real tmux for tests

Runs your program in a real pane and lets a test assert on what it drew. What
it starts ends with the test.

Reference: [pkg.go.dev](https://pkg.go.dev/github.com/libtmux/libtmux-go/tmux/tmuxtest),
[libtmux.org](https://libtmux.org/en/go/latest/reference/). Changelog:
[`CHANGELOG.md`](../CHANGELOG.md).

[`tmuxtest.NewServer`][tmuxtest-newserver] gives a test of tmux itself a server
of its own. This is the body of a test, in a package whose `TestMain` calls
[`tmuxtest.Main`][tmuxtest-main]:

<!-- docs:new-server -->

```go
// Given: ctx context.Context; t *testing.T
server := tmuxtest.NewServer(ctx, t)

session, err := server.NewSession(ctx, tmux.NewSessionRequest{
	Name: "under-test",
})
if err != nil {
	t.Fatal(err)
}
if name, _ := session.Name(); name != "under-test" {
	t.Errorf("session name = %q, want under-test", name)
}
```

<!-- docs:end -->

### [`workspace`](https://github.com/libtmux/libtmux-go/tree/master/workspace): tmuxp-style workspaces

Loads tmuxp-style YAML workspace files and builds them in tmux, from Go or with
the `tmux-workspace` command.

Reference: [pkg.go.dev](https://pkg.go.dev/github.com/libtmux/libtmux-go/workspace),
[libtmux.org](https://libtmux.org/en/go/latest/workspace/reference/),
[command reference](https://libtmux.org/en/go/latest/workspace/cli/). Changelog:
[`workspace/CHANGELOG.md`](../workspace/CHANGELOG.md).

Install the command:

```console
$ go install github.com/libtmux/libtmux-go/workspace/cmd/tmux-workspace@latest
```

With a [workspace file][workspace-file] saved as `project.yaml`, build it on a
tmux socket named `project` without attaching to it:

```console
$ tmux-workspace load \
    -L project \
    -d \
    ./project.yaml
```

### [`mcp`](https://github.com/libtmux/libtmux-go/tree/master/mcp): a tmux server for agents

Serves one tmux server to Model Context Protocol clients, as the
[`libtmux-mcp`][libtmux-mcp-command] command or from a program of your own.

Reference: [pkg.go.dev](https://pkg.go.dev/github.com/libtmux/libtmux-go/mcp),
[libtmux.org](https://libtmux.org/en/go/latest/mcp/reference/),
[tool reference](https://libtmux.org/en/go/latest/mcp/tools/). Changelog:
[`mcp/CHANGELOG.md`](../mcp/CHANGELOG.md).

Install the command:

```console
$ go install github.com/libtmux/libtmux-go/mcp/cmd/libtmux-mcp@latest
```

An MCP client starts the server itself and speaks to it over stdin and stdout.
Register it with Claude Code:

```console
$ claude mcp add tmux -- libtmux-mcp
```

Check which socket it reaches, and what that holds, without a client:

```console
$ libtmux-mcp -doctor
```

## What it leaves out

- **Live objects.** A [`Session`][tmux-session] or a [`Pane`][tmux-pane] is a
  record of what tmux reported when it was read.
  [`Session.Refresh`][tmux-session-refresh] asks again.
- **A terminal emulator.** [A capture][tmux-pane-capture] returns the screen
  tmux drew.
- **Your tmux configuration file.** Nothing here edits `~/.tmux.conf`, and
  [`ServerOptions.ConfigFile`][tmux-serveroptions-configfile] names another
  file for tmux to read.

## Support and status

- **No third-party Go dependencies.** The module imports only the standard
  library; tmux is required at runtime.
- **Go 1.26 or newer and tmux 3.3a or newer.** An older tmux gets
  [`tmux.ErrVersionTooLow`][tmux-errversiontoolow] before the requested
  operation. [The contract][contract-version] has the details.
- **Linux, including WSL, and macOS.** macOS is best-effort, with little CI
  coverage.
- **Unsettled API.** Any release may change exported identifiers. Pin an exact
  version.

## See also

The package documentation is written to be read start to finish. It covers
the task index, method-naming rules, snapshots and identity, execution
bindings, plans, filters, and the compatibility window:

```console
$ go doc github.com/libtmux/libtmux-go/tmux
```

| | |
| --- | --- |
| [Reference](https://libtmux.org/en/go/latest/reference/) | Every exported identifier, method, and field, one page each |
| [`docs/contracts.md`](docs/contracts.md) | What the library promises: the tmux version check |
| [`tmuxtest/`](tmuxtest/) | A real tmux server for your tests |
| [`../tmuxq/`](../tmuxq/) | Filtering helpers for the records this package returns |
| [`../examples/pane-io`](../examples/pane-io) | Type into a pane and wait for what the command prints, not for what you typed |
| [`../examples/`](../examples/) | Runnable programs |
| [`../CHANGELOG.md`](../CHANGELOG.md) | What each release of this module changed |
| [`../DESIGN.md`](../DESIGN.md) | Why the surface looks like this |
| [`../BENCHMARKS.md`](../BENCHMARKS.md) | What each transport costs |

[contract-version]: docs/contracts.md#the-tmux-version-check
[libtmux-mcp-command]: https://pkg.go.dev/github.com/libtmux/libtmux-go/mcp/cmd/libtmux-mcp
[tmux-commandresult-exitcode]: https://libtmux.org/en/go/latest/reference/tmux-commandresult-exitcode/
[tmux-errnotfound]: https://libtmux.org/en/go/latest/reference/tmux-errnotfound/
[tmux-errversiontoolow]: https://libtmux.org/en/go/latest/reference/tmux-errversiontoolow/
[tmux-newserver]: https://libtmux.org/en/go/latest/reference/tmux-newserver/
[tmux-package]: https://pkg.go.dev/github.com/libtmux/libtmux-go/tmux
[tmux-pane-capture]: https://libtmux.org/en/go/latest/reference/tmux-pane-capture/
[tmux-pane-kill]: https://libtmux.org/en/go/latest/reference/tmux-pane-kill/
[tmux-pane-waitfortext]: https://libtmux.org/en/go/latest/reference/tmux-pane-waitfortext/
[tmux-pane]: https://libtmux.org/en/go/latest/reference/tmux-pane/
[tmux-paneendederror]: https://libtmux.org/en/go/latest/reference/tmux-paneendederror/
[tmux-paneobservation-waitfor]: https://libtmux.org/en/go/latest/reference/tmux-paneobservation-waitfor/
[tmux-server-cmd]: https://libtmux.org/en/go/latest/reference/tmux-server-cmd/
[tmux-server-snapshot]: https://libtmux.org/en/go/latest/reference/tmux-server-snapshot/
[tmux-server]: https://libtmux.org/en/go/latest/reference/tmux-server/
[tmux-serveroptions-configfile]: https://libtmux.org/en/go/latest/reference/tmux-serveroptions-configfile/
[tmux-serveroptions-socketname]: https://libtmux.org/en/go/latest/reference/tmux-serveroptions-socketname/
[tmux-serveroptions-socketpath]: https://libtmux.org/en/go/latest/reference/tmux-serveroptions-socketpath/
[tmux-session-newwindow]: https://libtmux.org/en/go/latest/reference/tmux-session-newwindow/
[tmux-session-options]: https://libtmux.org/en/go/latest/reference/tmux-session-options/
[tmux-session-rawoption]: https://libtmux.org/en/go/latest/reference/tmux-session-rawoption/
[tmux-session-refresh]: https://libtmux.org/en/go/latest/reference/tmux-session-refresh/
[tmux-session-rename]: https://libtmux.org/en/go/latest/reference/tmux-session-rename/
[tmux-session-run]: https://libtmux.org/en/go/latest/reference/tmux-session-run/
[tmux-session-runprogram]: https://libtmux.org/en/go/latest/reference/tmux-session-runprogram/
[tmux-server-capability]: https://libtmux.org/en/go/latest/reference/tmux-server-capability/
[tmux-session-searchwindows]: https://libtmux.org/en/go/latest/reference/tmux-session-searchwindows/
[tmux-session-setmouse]: https://libtmux.org/en/go/latest/reference/tmux-session-setmouse/
[tmux-session-setoption]: https://libtmux.org/en/go/latest/reference/tmux-session-setoption/
[tmux-session-windows]: https://libtmux.org/en/go/latest/reference/tmux-session-windows/
[tmux-session]: https://libtmux.org/en/go/latest/reference/tmux-session/
[tmux-window-kill]: https://libtmux.org/en/go/latest/reference/tmux-window-kill/
[tmux-window-link]: https://libtmux.org/en/go/latest/reference/tmux-window-link/
[tmux-window-splitpane]: https://libtmux.org/en/go/latest/reference/tmux-window-splitpane/
[tmux-window]: https://libtmux.org/en/go/latest/reference/tmux-window/
[tmuxq-first]: https://libtmux.org/en/go/latest/reference/tmuxq-first/
[tmuxq-where]: https://libtmux.org/en/go/latest/reference/tmuxq-where/
[tmuxtest-main]: https://libtmux.org/en/go/latest/reference/tmuxtest-main/
[tmuxtest-newserver]: https://libtmux.org/en/go/latest/reference/tmuxtest-newserver/
[topic-errors]: https://libtmux.org/en/go/latest/topics/errors-and-exceptions/
[topic-options-and-hooks]: https://libtmux.org/en/go/latest/topics/options-and-hooks/
[workspace-file]: https://github.com/libtmux/libtmux-go/tree/master/workspace#a-workspace-file
