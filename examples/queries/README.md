# queries

Read a tmux server once, then ask that one read many things with `tmuxq`.

## Running it

```console
$ go -C examples run ./queries
```

It prints each filter beside the panes it selected, naming a pane by its
window and its index there:

<!-- docs:output examples/queries/output.txt -->

```text
3 panes, 2 active
tmux.PaneFilter{WindowIndexGTE: new(1)}: logs.0 logs.1
tmux.PaneFilter{Active: new(true), WindowIndex: new(1)}: logs.1
tmux.PaneFilter{Window: &tmux.WindowFilter{Name: new("logs")}}: logs.0 logs.1
tmux.PaneFilter{AnyOf: []tmux.PaneFilter{{Index: new(1)}, {WindowIndex: new(0)}}}: editor.0 logs.1
tmux.PaneFilter{Not: &tmux.PaneFilter{Active: new(true)}}: logs.0
tmux.PaneActiveIs(true): editor.0 logs.1
tmux.PaneIndexIs(0): editor.0 logs.0
tmux.WindowFilter{NameRegex: "^log"}: logs
tmux.WindowFilter{Active: new(true)}: editor
tmux.WindowNameIs("editor"): editor
tmux.SessionFilter{NameContains: new("or")}: work
tmux.SessionNameIs("work"): work
the only active pane of window 1: logs.1
the first pane with index 1: logs.1
```

<!-- docs:end -->

## The program

<!-- docs:file examples/queries/main.go -->

```go
// Command queries reads a tmux server once and asks that one read many things.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmuxq"
)

func main() {
	if err := run(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context) (err error) {
	directory, err := os.MkdirTemp("", "lt-queries-")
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
	session, err := server.NewSession(ctx, tmux.NewSessionRequest{
		Name: "work", WindowName: "editor",
	})
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}

	// Two windows to tell apart: "editor" holds one pane, and "logs" holds
	// two, the second of them active.
	request := tmux.NewWindowRequest{Name: new("logs")}
	logs, err := session.NewWindow(ctx, request)
	if err != nil {
		return fmt.Errorf("create window: %w", err)
	}
	split := tmux.SplitPaneRequest{Attach: true}
	if _, err := logs.SplitPane(ctx, split); err != nil {
		return fmt.Errorf("split window: %w", err)
	}

	// One read of the whole server. Each query filters it in Go, so none of
	// them sends tmux another command.
	snapshot, err := server.Snapshot(ctx)
	if err != nil {
		return fmt.Errorf("read tmux: %w", err)
	}
	panes := snapshot.Panes()

	active, err := tmuxq.Matching(panes, tmux.PaneActiveIs(true))
	if err != nil {
		return fmt.Errorf("match active panes: %w", err)
	}
	fmt.Println(len(panes), "panes,", len(active), "active")

	// Every other query is that call with a different filter. Each is printed
	// under its own source text, which the test holds it to.
	if err := ask(panes, where, []query[tmux.Pane]{
		{
			`tmux.PaneFilter{WindowIndexGTE: new(1)}`,
			tmux.PaneFilter{WindowIndexGTE: new(1)},
		},
		{
			`tmux.PaneFilter{Active: new(true), WindowIndex: new(1)}`,
			tmux.PaneFilter{Active: new(true), WindowIndex: new(1)},
		},
		{
			`tmux.PaneFilter{Window: &tmux.WindowFilter{Name: new("logs")}}`,
			tmux.PaneFilter{Window: &tmux.WindowFilter{Name: new("logs")}},
		},
		{
			`tmux.PaneFilter{AnyOf: []tmux.PaneFilter{{Index: new(1)}, {WindowIndex: new(0)}}}`,
			tmux.PaneFilter{
				AnyOf: []tmux.PaneFilter{
					{Index: new(1)},
					{WindowIndex: new(0)},
				},
			},
		},
		{
			`tmux.PaneFilter{Not: &tmux.PaneFilter{Active: new(true)}}`,
			tmux.PaneFilter{Not: &tmux.PaneFilter{Active: new(true)}},
		},
		{`tmux.PaneActiveIs(true)`, tmux.PaneActiveIs(true)},
		{`tmux.PaneIndexIs(0)`, tmux.PaneIndexIs(0)},
	}); err != nil {
		return err
	}
	if err := ask(snapshot.Windows(), windowNames, []query[tmux.Window]{
		{
			`tmux.WindowFilter{NameRegex: "^log"}`,
			tmux.WindowFilter{NameRegex: "^log"},
		},
		{
			`tmux.WindowFilter{Active: new(true)}`,
			tmux.WindowFilter{Active: new(true)},
		},
		{`tmux.WindowNameIs("editor")`, tmux.WindowNameIs("editor")},
	}); err != nil {
		return err
	}
	if err := ask(snapshot.Sessions(), sessionNames, []query[tmux.Session]{
		{
			`tmux.SessionFilter{NameContains: new("or")}`,
			tmux.SessionFilter{NameContains: new("or")},
		},
		{`tmux.SessionNameIs("work")`, tmux.SessionNameIs("work")},
	}); err != nil {
		return err
	}

	// First and ExactlyOne take a function rather than a filter, and
	// Predicate hands over the function a filter stands for.
	activeInLogs, err := tmux.PaneFilter{
		Active: new(true), WindowIndex: new(1),
	}.Predicate()
	if err != nil {
		return fmt.Errorf("compile filter: %w", err)
	}
	only, err := tmuxq.ExactlyOne(panes, activeInLogs)
	if err != nil {
		return fmt.Errorf("find the active pane of window 1: %w", err)
	}
	window, _ := only.Window()
	name, _ := window.Name()
	fmt.Printf("the only active pane of window 1: %s.%d\n", name, only.Index())

	// A function of your own goes in the same place.
	second := func(pane *tmux.Pane) bool { return pane.Index() == 1 }
	if pane, ok := tmuxq.First(panes, second); ok {
		fmt.Println("the first pane with index 1:", where([]tmux.Pane{pane}))
	}
	return nil
}

// query is a filter beside the source text that built it.
type query[T any] struct {
	source string
	filter tmuxq.Filter[T]
}

// ask runs each query against records and prints what it selected.
func ask[T any](records []T, name func([]T) string, queries []query[T]) error {
	for _, query := range queries {
		matched, err := tmuxq.Matching(records, query.filter)
		if err != nil {
			return fmt.Errorf("match with %s: %w", query.source, err)
		}
		fmt.Printf("%s: %s\n", query.source, name(matched))
	}
	return nil
}

func windowNames(windows []tmux.Window) string {
	names := make([]string, 0, len(windows))
	for _, window := range windows {
		name, _ := window.Name()
		names = append(names, name)
	}
	return strings.Join(names, " ")
}

func sessionNames(sessions []tmux.Session) string {
	names := make([]string, 0, len(sessions))
	for _, session := range sessions {
		name, _ := session.Name()
		names = append(names, name)
	}
	return strings.Join(names, " ")
}

// where names panes the way a person would: the window each is in, and its
// index there.
func where(panes []tmux.Pane) string {
	names := make([]string, 0, len(panes))
	for _, pane := range panes {
		window, _ := pane.Window()
		name, _ := window.Name()
		names = append(names, fmt.Sprintf("%s.%d", name, pane.Index()))
	}
	return strings.Join(names, " ")
}
```

<!-- docs:end -->

## What to look at

**Collect once, then query locally.** `server.Snapshot` gathers the server's
lists sequentially. Each query filters the captured slice in Go, so the tenth
question sends no further tmux command.

**A filter is a value.** `tmux.PaneFilter` fields combine with AND; `AnyOf` and
`Not` build the rest, and `Window` and `Session` reach the pane's window and
session. `tmux.PaneActiveIs(true)` shorthands the one-field filter.

**`Matching` reports the one error a filter can have.** A filter compiles
itself into a predicate, and an invalid one, such as a bad `NameRegex`, is
reported there rather than matching nothing.

**The helpers that take a function work on the same slices.** `First` reports
absence with comma-ok, and `ExactlyOne` returns `tmuxq.ErrNoMatch` or
`tmuxq.ErrMultipleMatches`.

[`filter-query`](../filter-query) sets this beside letting tmux do the
filtering, and [`any-slice`](../any-slice) uses the same helpers with no tmux
at all.

## Running its test

```console
$ go -C examples test ./queries
```

The test compares what the program prints with [`output.txt`](output.txt).
