---
port: go
route: concepts/queries
title: Filtering and queries
description: Filter captured Go tmux objects, handle missing and ambiguous results, and query related windows.
sidebar:
  label: Filtering and queries
  group: Concepts
  order: 4
tableOfContents: true
---

Read a snapshot once when several questions concern the same captured state.
[`tmuxq.Matching`](../../reference/tmuxq-matching/) applies typed filters in Go
without another tmux call. [`tmuxq.ExactlyOne`](../../reference/tmuxq-exactlyone/)
distinguishes an absent result from an ambiguous one. Neither reserves an
object for a later mutation.

[`SessionFilter`](../../reference/tmux-sessionfilter/) fields are ANDed.
`AnyOf` adds an OR condition; `Not` excludes a match. Names and regular
expressions are case sensitive unless the regular expression enables another
mode. A nil field leaves the criterion unset; a pointer to an empty string
still supplies a criterion. Since Go 1.26, the built-in new function takes a
value and makes these pointers.

## Setup and run

Use an empty directory on Linux or macOS with Go 1.26 or newer and
tmux 3.3a or newer. Save the module file and any complete Go program below. Each
program includes its imports and entry point; run it by filename so other
examples in the directory do not introduce duplicate `main` functions.

```gomod title="go.mod"
module example.com/concepts

go 1.26.0

require github.com/libtmux/libtmux-go v0.2.0
```

Each program starts its own tmux server on a socket in a new temporary
directory and creates two sessions: `work-one` with an `editor` window and
`work-two` with a `logs` window. Each pane runs `cat` to keep it alive. When the
program ends, `withServer` stops only that server and removes the directory,
including after an error. If tmux does not stop, the error names the directory
the program kept.

Resolve this module's dependencies. The module file requires `libtmux-go`
v0.2.0 from the Go module proxy ([source](https://github.com/libtmux/libtmux-go/tree/0bcfcf8e4bb6b7d387cfc237e01e4dcb48ae0358)):

```console
$ go mod tidy
```

The programs use a five-second context for tmux operations. Errors reach
`main`, which reports the error and exits unsuccessfully. Cleanup runs
independently of that context. A cancelled mutation can already have reached
tmux; inspect the current state before retrying it.

<a id="go-rust-java-c-typed-fields-that-fail-queries-at-compile-time"></a>
<a id="typed-and-local-filters"></a>

## Match names and combine conditions

Use `NameRegex` for a prefix, then combine it with exclusion. `AnyOf` accepts
either exact name. These queries all reuse the same snapshot. The final check
shows an invalid regular expression is an `ErrInvalidFilter` error, rather
than an empty result.

```go title="Local.go"
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/libtmux/libtmux-go/tmux"
	"github.com/libtmux/libtmux-go/tmuxq"
)

const limit = 5 * time.Second

func main() {
	if err := withServer(demonstrate); err != nil {
		log.Fatal(err)
	}
}

func demonstrate(ctx context.Context, server tmux.Server) error {
	snapshot, err := server.Snapshot(ctx)
	if err != nil {
		return err
	}
	cases := []struct {
		label  string
		filter tmux.SessionFilter
		want   string
	}{
		{"prefix", tmux.SessionFilter{NameRegex: "^work-"}, "work-one, work-two"},
		{"AND and NOT", tmux.SessionFilter{
			NameRegex: "^work-", Not: new(tmux.SessionNameIs("work-two")),
		}, "work-one"},
		{"OR", tmux.SessionFilter{AnyOf: []tmux.SessionFilter{
			tmux.SessionNameIs("work-one"), tmux.SessionNameIs("work-two"),
		}}, "work-one, work-two"},
		{"case-sensitive", tmux.SessionFilter{NameRegex: "^WORK-"}, ""},
	}
	for _, test := range cases {
		matches, err := tmuxq.Matching(snapshot.Sessions(), test.filter)
		if err != nil {
			return fmt.Errorf("%s: %w", test.label, err)
		}
		names := make([]string, 0, len(matches))
		for _, session := range matches {
			name, ok := session.Name()
			if !ok {
				return errors.New("session name was not captured")
			}
			names = append(names, name)
		}
		slices.Sort(names)
		got := strings.Join(names, ", ")
		if got != test.want {
			return fmt.Errorf("%s: got %q, want %q", test.label, got, test.want)
		}
		if got == "" {
			got = "(no matches)"
		}
		fmt.Printf("%s: %s\n", test.label, got)
	}
	_, err = tmuxq.Matching(snapshot.Sessions(), tmux.SessionFilter{NameRegex: "["})
	if !errors.Is(err, tmux.ErrInvalidFilter) {
		return fmt.Errorf("expected invalid filter, got %v", err)
	}
	fmt.Println("invalid regular expression: rejected")
	return nil
}

func withServer(demo func(context.Context, tmux.Server) error) (err error) {
	dir, err := os.MkdirTemp("", "libtmux-concepts-")
	if err != nil {
		return err
	}
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketPath: filepath.Join(dir, "tmux.sock"),
		ConfigFile: "/dev/null",
	})
	if err != nil {
		return errors.Join(err, os.RemoveAll(dir))
	}
	stop := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		defer cancel()
		if err := server.Kill(ctx); err != nil {
			return fmt.Errorf(
				"cannot stop tmux; kept %s: %w", dir, err,
			)
		}
		return os.RemoveAll(dir)
	}
	defer func() { err = errors.Join(err, stop()) }()
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	fixture := [][2]string{{"work-one", "editor"}, {"work-two", "logs"}}
	for _, names := range fixture {
		_, err := server.NewSession(ctx, tmux.NewSessionRequest{
			Name: names[0], WindowName: names[1], Command: "cat",
		})
		if err != nil {
			return err
		}
	}
	return demo(ctx, server)
}
```

```console
$ go run Local.go
```

Expected program output:

```text
prefix: work-one, work-two
AND and NOT: work-one
OR: work-one, work-two
case-sensitive: (no matches)
invalid regular expression: rejected
```

<a id="the-cardinality-contract-side-by-side"></a>
<a id="result-counts"></a>

## Distinguish missing and ambiguous results

Compile the typed filter, then use `ExactlyOne` when a later operation needs
one target. Check `ErrNoMatch` and `ErrMultipleMatches` with `errors.Is`, which
also works after wrapping the error with `%w`. Use `tmuxq.First` only when
choosing the first match is intentional; it cannot report ambiguity.

```go title="Cardinality.go"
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
	"github.com/libtmux/libtmux-go/tmuxq"
)

const limit = 5 * time.Second

func main() {
	if err := withServer(demonstrate); err != nil {
		log.Fatal(err)
	}
}

func demonstrate(ctx context.Context, server tmux.Server) error {
	sessions, err := server.Sessions(ctx)
	if err != nil {
		return err
	}
	cases := []struct {
		label  string
		filter tmux.SessionFilter
		want   error
	}{
		{"work-one", tmux.SessionNameIs("work-one"), nil},
		{"missing", tmux.SessionNameIs("missing"), tmuxq.ErrNoMatch},
		{"work-", tmux.SessionFilter{NameRegex: "^work-"}, tmuxq.ErrMultipleMatches},
	}
	for _, test := range cases {
		predicate, err := test.filter.Predicate()
		if err != nil {
			return err
		}
		selected, err := tmuxq.ExactlyOne(sessions, predicate)
		if !errors.Is(err, test.want) {
			return fmt.Errorf("%s: unexpected result: %v", test.label, err)
		}
		switch {
		case err == nil:
			name, ok := selected.Name()
			if !ok || name != test.label {
				return errors.New("selected the wrong session")
			}
			fmt.Printf("%s: selected\n", name)
		case errors.Is(err, tmuxq.ErrNoMatch):
			fmt.Printf("%s: absent\n", test.label)
		case errors.Is(err, tmuxq.ErrMultipleMatches):
			fmt.Printf("%s: ambiguous\n", test.label)
		}
	}
	return nil
}

func withServer(demo func(context.Context, tmux.Server) error) (err error) {
	dir, err := os.MkdirTemp("", "libtmux-concepts-")
	if err != nil {
		return err
	}
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketPath: filepath.Join(dir, "tmux.sock"),
		ConfigFile: "/dev/null",
	})
	if err != nil {
		return errors.Join(err, os.RemoveAll(dir))
	}
	stop := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		defer cancel()
		if err := server.Kill(ctx); err != nil {
			return fmt.Errorf(
				"cannot stop tmux; kept %s: %w", dir, err,
			)
		}
		return os.RemoveAll(dir)
	}
	defer func() { err = errors.Join(err, stop()) }()
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	fixture := [][2]string{{"work-one", "editor"}, {"work-two", "logs"}}
	for _, names := range fixture {
		_, err := server.NewSession(ctx, tmux.NewSessionRequest{
			Name: names[0], WindowName: names[1], Command: "cat",
		})
		if err != nil {
			return err
		}
	}
	return demo(ctx, server)
}
```

```console
$ go run Cardinality.go
```

Expected program output:

```text
work-one: selected
missing: absent
work-: ambiguous
```

## Filter related windows and compare a live listing

[`WindowRel`](../../reference/tmux-windowrel/) supports `Some`, `Every` and
`None`. For a captured empty relation, `Every` and `None` are true and `Some`
is false. An uncaptured relation matches none of those quantifiers. Check
`Session.Windows()` when missing relations should be an application error.

The program checks all three quantifiers against the captured hierarchy.
It then sends a [`FormatFilter`](../../reference/tmux-formatfilter/) to
[`Server.SearchSessions`](../../reference/tmux-server-searchsessions/).
That expression runs inside tmux and returns only session records. It does
not capture their windows, so treating the result as a session with no
`editor` window would be incorrect.

```go title="Relations.go"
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
	"github.com/libtmux/libtmux-go/tmuxq"
)

const limit = 5 * time.Second

func main() {
	if err := withServer(demonstrate); err != nil {
		log.Fatal(err)
	}
}

func demonstrate(ctx context.Context, server tmux.Server) error {
	snapshot, err := server.Snapshot(ctx)
	if err != nil {
		return err
	}
	editor := tmux.WindowNameIs("editor")
	cases := []struct {
		label    string
		relation tmux.WindowRel
		want     string
	}{
		{"some editor", tmux.WindowRel{Some: &editor}, "work-one"},
		{"no editor", tmux.WindowRel{None: &editor}, "work-two"},
		{"every window is editor", tmux.WindowRel{Every: &editor}, "work-one"},
	}
	for _, test := range cases {
		matches, err := tmuxq.Matching(snapshot.Sessions(), tmux.SessionFilter{Windows: &test.relation})
		if err != nil {
			return err
		}
		if len(matches) != 1 {
			return fmt.Errorf("%s: expected one match, got %d", test.label, len(matches))
		}
		name, ok := matches[0].Name()
		if !ok || name != test.want {
			return fmt.Errorf("%s: unexpected session %q", test.label, name)
		}
		fmt.Printf("%s: %s\n", test.label, name)
	}

	filter := tmux.FormatFilter("#{==:#{session_name},work-one}")
	live, err := server.SearchSessions(ctx, &filter)
	if err != nil {
		return err
	}
	if len(live) != 1 {
		return errors.New("live filter should return work-one")
	}
	if _, captured := live[0].Windows(); captured {
		return errors.New("a session-only listing should not contain window relations")
	}
	matches, err := tmuxq.Matching(live, tmux.SessionFilter{Windows: &tmux.WindowRel{None: &editor}})
	if err != nil {
		return err
	}
	if len(matches) != 0 {
		return errors.New("an uncaptured relation is not an empty relation")
	}
	fmt.Println("live session listing: window relations not captured")
	return nil
}

func withServer(demo func(context.Context, tmux.Server) error) (err error) {
	dir, err := os.MkdirTemp("", "libtmux-concepts-")
	if err != nil {
		return err
	}
	server, err := tmux.NewServer(tmux.ServerOptions{
		SocketPath: filepath.Join(dir, "tmux.sock"),
		ConfigFile: "/dev/null",
	})
	if err != nil {
		return errors.Join(err, os.RemoveAll(dir))
	}
	stop := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		defer cancel()
		if err := server.Kill(ctx); err != nil {
			return fmt.Errorf(
				"cannot stop tmux; kept %s: %w", dir, err,
			)
		}
		return os.RemoveAll(dir)
	}
	defer func() { err = errors.Join(err, stop()) }()
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	fixture := [][2]string{{"work-one", "editor"}, {"work-two", "logs"}}
	for _, names := range fixture {
		_, err := server.NewSession(ctx, tmux.NewSessionRequest{
			Name: names[0], WindowName: names[1], Command: "cat",
		})
		if err != nil {
			return err
		}
	}
	return demo(ctx, server)
}
```

```console
$ go run Relations.go
```

Expected program output:

```text
some editor: work-one
no editor: work-two
every window is editor: work-one
live session listing: window relations not captured
```

## Choose local or tmux-side filtering

Typed `SessionFilter`, `WindowFilter`, `PaneFilter` and `ClientFilter` inspect
materialized Go records. A `FormatFilter` is instead a tmux format expression
passed to a live listing. It is not a serialized Go predicate. Do not build
format expressions by interpolating arbitrary input; use a typed local
filter for application-provided values.

Use a new snapshot when repeating a decision must observe recent changes.
The [rename example](../server-session-window-pane/#walk-a-capture-and-observe-a-rename)
shows the old and new values together. A successful lookup does not guarantee
that the object still exists when a later command runs; check that command's
error even after the query succeeds.
