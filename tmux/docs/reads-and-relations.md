# Read costs and relation completeness

Every `tmux` method either inspects materialized snapshot state in memory (0
tmux commands) or runs tmux commands to read live state. This guide explains what
each read operation costs on the wire and which relationship accessors report
`ok == true` on the returned records.

## Read costs in tmux commands

On an unbound subprocess [`Server`][tmux-server], a live read runs an opening
hook-free `run-shell -C` daemon identity and version probe and a closing
identity probe to catch server replacement during collection. The very first
read on a fresh unbound `Server` whose endpoint version check is not cached yet
runs one additional `run-shell -C` version probe on the first listing (`+1`
command once per server). On a daemon-bound handle (a [`Connection`][tmux-connection]
or a record returned by a snapshot or probe), those probes are skipped once the
daemon identity is known.

| Operation | Unbound `Server` (warm / first cold) | Daemon-bound handle | What it reads |
| --- | --- | --- | --- |
| [`Server.Snapshot`][tmux-server-snapshot] | 6 commands (7 cold) | 4 commands | `list-sessions`, `list-windows -a`, `list-panes -a`, `list-clients` (+ probes) |
| [`Server.Sessions`][tmux-server-sessions], [`Windows`][tmux-server-windows], [`Panes`][tmux-server-panes], [`Clients`][tmux-server-clients] | 6 commands each (7 cold) | 4 commands each | Calls `Server.Snapshot` internally and returns one slice |
| [`Server.SearchSessions`][tmux-server-searchsessions], `SearchWindows`, `SearchPanes`, `SearchClients`, `Session.Search*`, `Window.SearchPanes` | 3 commands (4 cold) | 1 command | One targeted `list-*` query with optional `-f` [`FormatFilter`][tmux-formatfilter] |
| Point lookups (`Server.Session`, `Window`, `Pane`, `Client`) and `Refresh` | 3 commands (4 cold) | 1 command | One targeted `list-*` query resolved to a standalone record |
| `Session.ResolveActiveWindow`, `ResolveActivePane`, `Window.ResolveSession`, `ResolveActivePane`, `Pane.ResolveWindow`, `Pane.ResolveSession` | 3 commands (4 cold) | 1 command | Narrowed single-scope `list-panes` or `list-windows` |
| `snapshot.Sessions()`, `Windows()`, `Panes()`, `Clients()`, record getters, `Formats()`, relation accessors, [`WithoutSnapshot`][tmux-pane-withoutsnapshot] | 0 commands | 0 commands | Pure in-memory reads over the captured snapshot |

Prefer one shared [`Server.Snapshot`][tmux-server-snapshot] over calling
`Server.Sessions`, `Server.Windows`, `Server.Panes`, and `Server.Clients`
separately: reading four collections one by one costs `24` commands on a warm
unbound server (`25` cold, or `16` on a bound handle), whereas one shared
snapshot costs `6` (`7` cold, or `4` bound) total.

When you only need filtered rows without cross-entity graphs, use
`Server.Search*` or scoped `Session.Search*` / `Window.SearchPanes` (`3`
commands warm unbound, `4` first cold read, `1` bound). On tmux 3.7 and newer,
[`Session.OpenControl`][tmux-session-opencontrol] replaces subprocess startup
per command with persistent control-mode lanes.

## Relation availability and completeness

To-many relation accessors (`Session.Windows`, `Session.Panes`, `Window.Panes`,
`Window.LinkedSessions`) and to-one navigation (`Window.Session`, `Pane.Window`,
`Pane.Session`, `Client.Attached*`) return `(T, bool)`. A `false` second result
means the backing snapshot did not completely materialize that relationship, not
that the object has zero children in tmux.

The backing snapshot tracks completeness per relationship kind (`listed*` flags),
not just per record type:

| How the record was obtained | Complete to-many relations (`ok == true`) | Unmaterialized (`ok == false`) |
| --- | --- | --- |
| [`Server.Snapshot`][tmux-server-snapshot], `Server.Sessions` / `Windows` / `Panes` / `Clients` | `Session.Windows`, `Session.Panes`, `Window.Panes`, `Window.LinkedSessions` | — |
| `Session.ResolveActiveWindow`, `Session.ResolveActivePane` | Returned `Session.Windows`/`Panes`, and `Window.Panes` for that session's windows | `Window.LinkedSessions` |
| `Window.ResolveSession` | Returned `Session.Windows` | `Session.Panes`, `Window.Panes`, `Window.LinkedSessions` |
| `Window.ResolveActivePane`, `Pane.ResolveWindow`, `Pane.ResolveSession` | Returned `Window.Panes` | `Session.Windows`, `Session.Panes`, `Window.LinkedSessions` |
| `Server.Session` / `Window` / `Pane` / `Client`, `Refresh`, `Search*`, `WithoutSnapshot` | — | All to-many and parent to-one relations (point lookups, `Refresh`, and `Search*` materialize no cross-type graph) |

Because completeness is tracked per relationship, a narrowed resolver never
produces a misleading partial slice with `ok == true`. For example,
`Pane.ResolveWindow` materializes the pane's `Window`, that window's panes, and
its parent `Session` by listing only that window's panes: on `window.Session()`,
`WindowCount()` still reports tmux's materialized count (`#{session_windows}`),
while `session.Windows()` and `session.Panes()` report `(nil, false)` because
only one window of that session was listed. Call
[`Session.SearchWindows`][tmux-session-searchwindows] or
[`Server.Snapshot`][tmux-server-snapshot] when you need every window in the
session.

Snapshot records also keep the full snapshot graph alive in memory so
relationship navigation works offline. When holding long-lived handles without
needing graph traversal, call `WithoutSnapshot()` to drop the snapshot reference
zero-cost while keeping the record's own fields, `Formats()`, and daemon
provenance intact.

[tmux-connection]: https://libtmux.org/en/go/latest/reference/tmux-connection/
[tmux-formatfilter]: https://libtmux.org/en/go/latest/reference/tmux-formatfilter/
[tmux-pane-withoutsnapshot]: https://libtmux.org/en/go/latest/reference/tmux-pane-withoutsnapshot/
[tmux-server]: https://libtmux.org/en/go/latest/reference/tmux-server/
[tmux-server-clients]: https://libtmux.org/en/go/latest/reference/tmux-server-clients/
[tmux-server-panes]: https://libtmux.org/en/go/latest/reference/tmux-server-panes/
[tmux-server-searchsessions]: https://libtmux.org/en/go/latest/reference/tmux-server-searchsessions/
[tmux-server-sessions]: https://libtmux.org/en/go/latest/reference/tmux-server-sessions/
[tmux-server-snapshot]: https://libtmux.org/en/go/latest/reference/tmux-server-snapshot/
[tmux-server-windows]: https://libtmux.org/en/go/latest/reference/tmux-server-windows/
[tmux-session-opencontrol]: https://libtmux.org/en/go/latest/reference/tmux-session-opencontrol/
[tmux-session-searchwindows]: https://libtmux.org/en/go/latest/reference/tmux-session-searchwindows/
