---
title: "Inspect a workspace through MCP"
description: "Connect the Go MCP server to a session loaded by the Go workspace CLI."
port: go
product: workspace
sidebar:
  label: "Inspect through MCP"
  group: "Guides"
  order: 28
tableOfContents: true
---

Inspect the session you loaded with the Go workspace CLI by pointing its MCP
server at the same tmux socket. The loaded windows and panes are ordinary tmux
objects; discovery returns their existing IDs.

Continue the [installation walkthrough](../installation/#load-and-inspect)
through its detached load, keeping that shell and `WORKSPACE_TMP` available.
Leave the `workspace-guide` session running.

<a id="build-the-mcp-server"></a>

## Install the MCP server

```console
$ go install github.com/libtmux/libtmux-go/mcp/cmd/libtmux-mcp@v0.2.0
```

Go puts `libtmux-mcp` beside `tmux-workspace`. Put that directory on your MCP
client's `PATH`, or give the client the executable's absolute path.

## Select the same socket

Configure an MCP client to launch the following command with the shown
environment. The client owns the process's standard input and output for
JSON-RPC messages.

```console
$ LIBTMUX_TOOLSETS=inspect libtmux-mcp \
    -socket-path "$WORKSPACE_TMP/tmux.sock"
```

In a client's configuration file, use absolute executable or script paths and
expand `WORKSPACE_TMP` to its actual value. Configuration files do not perform
shell variable expansion.

For a workspace loaded with `-L NAME`, use MCP's `-socket-name NAME` instead.
These MCP options use a single dash. Keep the same tmux executable on `PATH` for
both processes.

## Inspect and wait

1. Discover tools with `tools/list` and read the `tmux://capabilities` resource.
   Confirm that its resolved endpoint matches the loaded socket.
2. Call [list_sessions][mcp-source], then [list_windows][mcp-source] with
   `session: "workspace-guide"`, and [list_panes][mcp-source]. Retain the
   returned session, window and pane IDs.
3. Select one returned pane ID for capture or a bounded text wait. Use the
   argument names below; discover the full schema before adding options.

| Tool | Arguments |
| --- | --- |
| [capture_pane][mcp-source] | `"pane_id"`, `"max_lines"`; optional `"history"` |
| [wait_for_text][mcp-source] | `"pane_id"`, `"patterns"`, `"timeout"` in seconds |

Set `"timeout"` to `10` for a ten-second wait. A pending wait permits other
inspection calls on the same connection. To check that behavior, start a wait
for text absent from the pane, then request [list_panes][mcp-source] before its
deadline. Client cancellation uses `notifications/cancelled` with the
outstanding request ID; the connection remains usable for inspection.

Use returned pane IDs for capture and snapshots. [wait_for_text][mcp-source]
treats its patterns as literal text unless you enable its `"regex"` option.
Discover the current schema before using cursor or history options.

If discovery does not show `workspace-guide`, compare the resolved socket in
capabilities with the CLI's `-S` path. A different socket selects a different
daemon even when session names match.

## Close the connection

Close the MCP connection's standard input to stop the server and release pending
work. This separately loaded workspace remains running. When you finish the
walkthrough, remove only its session on the same socket:

```console
$ tmux \
    -S "$WORKSPACE_TMP/tmux.sock" \
    kill-session \
    -t '=workspace-guide'
```

The configuration remains in the temporary directory until you remove it.

The release's documentation describes the [MCP server][mcp-source] and the
[workspace CLI][workspace-source]. [Connect an MCP
client](../../../mcp/guides/connect-client/) covers socket and tool selection.
Use the tool schema from the executable you launch.

[workspace-source]: https://github.com/libtmux/libtmux-go/blob/0bcfcf8e4bb6b7d387cfc237e01e4dcb48ae0358/workspace/CLI.md
[mcp-source]: https://github.com/libtmux/libtmux-go/blob/0bcfcf8e4bb6b7d387cfc237e01e4dcb48ae0358/mcp/TOOLS.md
