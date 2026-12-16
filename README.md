<!-- libtmux-logo -->
<div align="center">
  <picture>
    <source srcset="assets/logo.svg" type="image/svg+xml">
    <img src="assets/logo.png" width="128" height="128" alt="libtmux for Go">
  </picture>
</div>
<!-- /libtmux-logo -->

<div align="center">

# libtmux for Go

Drive tmux from Go: [sessions][tmux-session], [windows][tmux-window] and
[panes][tmux-pane] as typed values, [options and hooks][topic-options-and-hooks]
as typed accessors, and [errors][topic-errors] classified by what tmux refused.

[![tests](https://github.com/libtmux/libtmux-go/actions/workflows/tests.yml/badge.svg)](https://github.com/libtmux/libtmux-go/actions/workflows/tests.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/libtmux/libtmux-go/tmux.svg)](https://pkg.go.dev/github.com/libtmux/libtmux-go/tmux)
[![libtmux.org](https://img.shields.io/badge/docs-libtmux.org-0b7285)](https://libtmux.org/en/go/)
[![license](https://img.shields.io/badge/license-MIT-blue)](https://github.com/libtmux/libtmux-go/blob/master/LICENSE)
[![workspace reference](https://img.shields.io/badge/workspace-reference-007d9c?logo=go&logoColor=white)](https://pkg.go.dev/github.com/libtmux/libtmux-go/workspace)
[![mcp reference](https://img.shields.io/badge/mcp-reference-007d9c?logo=go&logoColor=white)](https://pkg.go.dev/github.com/libtmux/libtmux-go/mcp)

</div>

[Run a command][tmux-session-run], [find][tmux-server-sessions] and
[filter][tmuxq-matching] what tmux holds, [type and
wait][tmux-pane-waitfortext] for an answer, and [hear
changes][tmux-session-opennotifications] as they happen.

```console
$ go get github.com/libtmux/libtmux-go/tmux@latest
```

Needs Go 1.26 or newer and tmux 3.3a or newer on a Unix host; older tmux returns
[`tmux.ErrVersionTooLow`][tmux-errversiontoolow] before running anything. Releases
are `0.x.y` pre-1.0 alphas: pin an exact version and read the
[changelog](CHANGELOG.md), [contracts](tmux/docs/contracts.md), and
[read-cost guide](tmux/docs/reads-and-relations.md).

**Contents** — [Quick start](#quick-start) ·
[Find and inspect](#find-and-inspect) ·
[Type, wait, and watch](#type-wait-and-watch) ·
[Plan and transport](#plan-and-transport) ·
[Testing](#testing) · [Packages](#packages) ·
[Support and status](#support-and-status)

## Quick start

Run a command on an isolated temporary tmux server with
[`tmux.WithTempServer`][tmux-withtempserver]:

<!-- docs:quickstart -->

```go
// Given: ctx context.Context
return tmux.WithTempServer(
	ctx, tmux.ServerOptions{},
	func(ctx context.Context, server tmux.Server) error {
		req := tmux.NewSessionRequest{Name: "demo"}
		session, err := server.NewSession(ctx, req)
		if err != nil {
			return err
		}
		res, err := session.Run(
			ctx, "echo hello from tmux", tmux.RunOptions{},
		)
		if err != nil {
			return err
		}
		for _, line := range res.Lines {
			fmt.Println(line)
		}
		fmt.Println("exit status:", res.Status)
		return nil
	},
)
```

<!-- docs:end -->

Complete runnable program: [`examples/quickstart`](examples/quickstart).

<!-- docs:output examples/quickstart/output.txt -->

```text
hello from tmux
exit status: 0
```

<!-- docs:end -->

With no socket in [`ServerOptions`][tmux-serveroptions], [`NewServer`][tmux-newserver]
honors `LIBTMUX_SOCKET_PATH`, then `LIBTMUX_SOCKET`, and otherwise targets your
default tmux server. [`Session.Run`][tmux-session-run] allocates a temporary
window and pty, waits for completion, and returns the exit status and rendered
screen; see [`examples/run-to-completion`](examples/run-to-completion) for
tmux 3.8 managed literal execution via [`Session.RunProgram`][tmux-session-runprogram].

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

## Find and inspect

[`Server.Snapshot`][tmux-server-snapshot] captures sessions, winlinks, panes,
and clients together, and [`tmuxq.Matching`][tmuxq-matching] filters them in
Go with zero extra tmux commands:

<!-- docs:query-in-go -->

```go
// Given: ctx context.Context; server tmux.Server
snapshot, err := server.Snapshot(ctx)
if err != nil {
	return err
}
active, err := tmuxq.Matching(snapshot.Panes(), tmux.PaneActiveIs(true))
if err != nil {
	return err
}
fmt.Println("active panes:", len(active))
```

<!-- docs:end -->

For filtered server-side listings without cross-entity graphs, use
[`Server.SearchSessions`][tmux-server-searchsessions] (`3` commands on a warm
unbound `Server`, `4` on its first cold read, `1` on a daemon-bound handle):

<!-- docs:query-in-tmux -->

```go
// Given: ctx context.Context; server tmux.Server
live := tmux.FormatFilter("#{==:#{session_name},libtmux-filter}")
sessions, err := server.SearchSessions(ctx, &live)
if err != nil {
	return err
}
fmt.Println("live matches:", len(sessions))
```

<!-- docs:end -->

Held records are immutable snapshots: [`Session.Refresh`][tmux-session-refresh]
asks tmux again and returns a replacement without mutating the caller's value:

<!-- docs:refresh -->

```go
// Given: ctx context.Context; session tmux.Session
// session was renamed above, so it still says "old". Refresh asks tmux
// again and returns a replacement; session itself does not change.
fresh, err := session.Refresh(ctx)
if err != nil {
	return fmt.Errorf("refresh session: %w", err)
}
name, _ := fresh.Name()
fmt.Println("refreshed record:", name)
```

<!-- docs:end -->

Complete runnable programs: [`examples/filter-query`](examples/filter-query)
and [`examples/object-model`](examples/object-model). See
[Read costs and relation completeness](tmux/docs/reads-and-relations.md) for exact
subprocess counts (`Snapshot` vs `Search*` vs convenience listers) and why
relation accessors return `(T, bool)`.

## Type, wait, and watch

Write input through [`Pane.Writer`][tmux-pane-writer] (`io.Writer`), wait for
screen text on every release with [`Pane.WaitForText`][tmux-pane-waitfortext],
or wait on new pane output after a baseline with
[`PaneObservation.WaitFor`][tmux-paneobservation-waitfor] (tmux 3.7+):

<!-- docs:pane-wait -->

```go
// Given: ctx context.Context; pane tmux.Pane
// Open the observation before typing, so no output is missed.
output, err := pane.OpenObservation(ctx)
if err != nil {
	return fmt.Errorf("observe pane: %w", err)
}
defer func() { err = errors.Join(err, output.Close()) }()

// A pane is an io.Writer, and a newline is the Enter key.
command := `echo "6 x 7 = $((6 * 7))"`
if _, err := fmt.Fprintln(pane.Writer(ctx), command); err != nil {
	return fmt.Errorf("type command: %w", err)
}
// The terminal echoes what is typed, so wait for the answer: the typed
// line says "$((6 * 7))" and never "42".
if _, err := output.WaitFor(ctx, func(text string) bool {
	return strings.Contains(text, "6 x 7 = 42")
}); err != nil {
	return fmt.Errorf("wait for answer: %w", err)
}
fmt.Println("the pane answered 6 x 7 = 42")
```

<!-- docs:end -->

Subscribe to live tmux control notifications (`%session-renamed`,
`%window-add`, format subscriptions) on tmux 3.7+ with
[`Session.OpenNotifications`][tmux-session-opennotifications]:

<!-- docs:watching -->

```go
// Given: ctx context.Context; session tmux.Session
stream, err := session.OpenNotifications(ctx, tmux.NotificationOptions{})
if err != nil {
	return fmt.Errorf("open notification stream: %w", err)
}
defer func() { err = errors.Join(err, stream.Close()) }()

// Rename after subscribing; notifications do not include earlier changes.
if _, err := session.Rename(ctx, "control-example"); err != nil {
	return fmt.Errorf("rename session: %w", err)
}

for {
	notification, err := stream.Next(ctx)
	if err != nil {
		return fmt.Errorf("read notification: %w", err)
	}
	fmt.Printf("notification: %s\n", notification.Kind())
	if notification.Kind() == tmux.ControlNotificationSessionRenamed {
		fmt.Println("heard the rename")
		break
	}
}
```

<!-- docs:end -->

Complete runnable programs: [`examples/pane-io`](examples/pane-io),
[`examples/byte-streams`](examples/byte-streams), and
[`examples/control-mode-subscribe`](examples/control-mode-subscribe).

## Plan and transport

Build multi-step tmux workflows offline with [`Plan`][tmux-newplan] and forward
references (`Ref`), preview exact commands, and run them in grouped batches:

<!-- docs:planning-run -->

```go
// Given: ctx context.Context; server tmux.Server; plan *tmux.Plan
result, err := plan.Run(ctx, server)
if err != nil {
	return fmt.Errorf("run plan: %w", err)
}
if !result.OK() {
	return fmt.Errorf("plan did not complete: %w", result.Err())
}

// Results remain per operation even when operations share an invocation.
for index, op := range result.Ops {
	fmt.Printf("step %d %-16s %-8s created %q stdout %q\n",
		index, op.Command, op.Status, op.Created, op.Stdout)
}
```

<!-- docs:end -->

Complete runnable programs: [`examples/planned-build`](examples/planned-build),
[`examples/fast-path`](examples/fast-path),
[`examples/option-hook-editing`](examples/option-hook-editing) (via
`EditOptions()` and `FormatValues`), and [`BENCHMARKS.md`](BENCHMARKS.md).

## Testing

[`tmuxtest.NewServer`][tmuxtest-newserver] runs each test against an isolated
socket and cleans it up when the test ends:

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

Failed waits report the captured pane text (`WaitForText`), and
[`tmuxtest.ScriptedTmux`][tmuxtest-scriptedtmux] stubs tmux replies in memory.
Complete runnable example: [`examples/testing-a-program`](examples/testing-a-program).

## Packages

| Module / Package | Source | Reference | What it is |
| --- | --- | --- | --- |
| `tmux` | [`tmux/`](tmux/) | [pkg.go.dev](https://pkg.go.dev/github.com/libtmux/libtmux-go/tmux) | Core library: server, hierarchy, snapshots, control mode, options, hooks, formats, filters, plans |
| `tmuxq` | [`tmuxq/`](tmuxq/) | [pkg.go.dev](https://pkg.go.dev/github.com/libtmux/libtmux-go/tmuxq) | Model-free generic filters and slice/`iter.Seq` helpers |
| `tmuxtest` | [`tmux/tmuxtest/`](tmux/tmuxtest/) | [pkg.go.dev](https://pkg.go.dev/github.com/libtmux/libtmux-go/tmux/tmuxtest) | Real isolated tmux servers and scripted test fixtures |
| `mcp` | [`mcp/`](mcp/) | [pkg.go.dev](https://pkg.go.dev/github.com/libtmux/libtmux-go/mcp) | MCP server for AI agents (`go install github.com/libtmux/libtmux-go/mcp/cmd/libtmux-mcp@latest`) |
| `workspace` | [`workspace/`](workspace/) | [pkg.go.dev](https://pkg.go.dev/github.com/libtmux/libtmux-go/workspace) | tmuxp-style YAML workspace loader and CLI (`tmux-workspace`) |
| `benchmarks` | [`benchmarks/`](benchmarks/) | — | Subprocess vs chained vs control-mode vs observation timings |

More in [`examples/`](examples/), [`tmux/README.md`](tmux/README.md),
[`mcp/TOOLS.md`][mcp-tools], and [`workspace/CLI.md`][workspace-cli-md].

### [`tmux`](https://github.com/libtmux/libtmux-go/tree/master/tmux): core library

Standard-library tmux client ([pkg.go.dev](https://pkg.go.dev/github.com/libtmux/libtmux-go/tmux),
[contracts](tmux/docs/contracts.md), [read costs](tmux/docs/reads-and-relations.md)).

### [`tmuxq`](https://github.com/libtmux/libtmux-go/tree/master/tmuxq): slice and filter helpers

Zero-dependency `Where`, `First`, `ExactlyOne`, and `Matching` ([pkg.go.dev](https://pkg.go.dev/github.com/libtmux/libtmux-go/tmuxq)).

### [`tmuxtest`](https://github.com/libtmux/libtmux-go/tree/master/tmux/tmuxtest): isolated real-tmux test harness

Runs tests against private disposable servers ([pkg.go.dev](https://pkg.go.dev/github.com/libtmux/libtmux-go/tmux/tmuxtest)).

### [`workspace`](https://github.com/libtmux/libtmux-go/tree/master/workspace): tmuxp-style workspaces

YAML workspace loader, builder, and `tmux-workspace` CLI ([pkg.go.dev](https://pkg.go.dev/github.com/libtmux/libtmux-go/workspace)).

### [`mcp`](https://github.com/libtmux/libtmux-go/tree/master/mcp): MCP server for agents

Detached-safe `libtmux-mcp` stdio/HTTP server ([pkg.go.dev](https://pkg.go.dev/github.com/libtmux/libtmux-go/mcp), [`TOOLS.md`][mcp-tools]).

## Support and status

- **No third-party Go dependencies** in the core module (`tmux` + `tmuxq`).
- **Go 1.26 or newer and tmux 3.3a or newer on Unix** (Linux primary, including
  WSL; macOS best-effort; tmux [release candidates][tmux-release-candidates]
  unsupported).
- **Pre-1.0 alpha.** Released APIs may change across `0.x.y` releases; pin an
  exact module tag (`vX.Y.Z`, `mcp/vX.Y.Z`, `workspace/vX.Y.Z`).
- **Leaves out** implicit background refresh on records, terminal emulation,
  and edits to `~/.tmux.conf`.

[Reference][go-reference] · [`DESIGN.md`](DESIGN.md) ·
[`capabilities.json`](capabilities.json) · [`CHANGELOG.md`](CHANGELOG.md) ·
[Contributing](.github/CONTRIBUTING.md) · [AI policy][ai-policy] · [MIT License](LICENSE)

Part of [libtmux.org](https://libtmux.org/) alongside Python
[`libtmux`](https://github.com/tmux-python/libtmux) and [tmux][tmux].

[ai-policy]: https://libtmux.org/en/meta/ai-policy/
[go-reference]: https://libtmux.org/en/go/latest/reference/
[mcp-tools]: https://github.com/libtmux/libtmux-go/blob/master/mcp/TOOLS.md
[tmux-errversiontoolow]: https://libtmux.org/en/go/latest/reference/tmux-errversiontoolow/
[tmux-newplan]: https://libtmux.org/en/go/latest/reference/tmux-newplan/
[tmux-newserver]: https://libtmux.org/en/go/latest/reference/tmux-newserver/
[tmux-pane-waitfortext]: https://libtmux.org/en/go/latest/reference/tmux-pane-waitfortext/
[tmux-pane-writer]: https://libtmux.org/en/go/latest/reference/tmux-pane-writer/
[tmux-pane]: https://libtmux.org/en/go/latest/reference/tmux-pane/
[tmux-paneobservation-waitfor]: https://libtmux.org/en/go/latest/reference/tmux-paneobservation-waitfor/
[tmux-release-candidates]: https://libtmux.org/en/tmux/guides/tmux-support/#release-candidates
[tmux-server-searchsessions]: https://libtmux.org/en/go/latest/reference/tmux-server-searchsessions/
[tmux-server-sessions]: https://libtmux.org/en/go/latest/reference/tmux-server-sessions/
[tmux-server-snapshot]: https://libtmux.org/en/go/latest/reference/tmux-server-snapshot/
[tmux-serveroptions]: https://libtmux.org/en/go/latest/reference/tmux-serveroptions/
[tmux-session-opennotifications]: https://libtmux.org/en/go/latest/reference/tmux-session-opennotifications/
[tmux-session-refresh]: https://libtmux.org/en/go/latest/reference/tmux-session-refresh/
[tmux-session-run]: https://libtmux.org/en/go/latest/reference/tmux-session-run/
[tmux-session-runprogram]: https://libtmux.org/en/go/latest/reference/tmux-session-runprogram/
[tmux-session]: https://libtmux.org/en/go/latest/reference/tmux-session/
[tmux-window]: https://libtmux.org/en/go/latest/reference/tmux-window/
[tmux-withtempserver]: https://libtmux.org/en/go/latest/reference/tmux-withtempserver/
[tmux]: https://github.com/tmux/tmux
[tmuxq-matching]: https://libtmux.org/en/go/latest/reference/tmuxq-matching/
[tmuxtest-newserver]: https://libtmux.org/en/go/latest/reference/tmuxtest-newserver/
[tmuxtest-scriptedtmux]: https://libtmux.org/en/go/latest/reference/tmuxtest-scriptedtmux/
[topic-errors]: https://libtmux.org/en/go/latest/topics/errors-and-exceptions/
[topic-options-and-hooks]: https://libtmux.org/en/go/latest/topics/options-and-hooks/
[workspace-cli-md]: https://github.com/libtmux/libtmux-go/blob/master/workspace/CLI.md
