---
title: Connect an MCP client
description: Install libtmux-mcp, choose its tmux server, and diagnose startup and shutdown.
port: go
product: mcp
equivalence: mcp-client-setup
sidebar:
  group: Guides
  order: 10
---

An MCP client starts `libtmux-mcp` and exchanges protocol messages over stdin
and stdout. The executable selects one tmux server at startup. Its diagnostics
go to stderr, which the client should retain in its server log.

## Install the command

Use Go 1.26 or newer and tmux 3.3a or newer on Linux, macOS, or WSL. Install the
[published MCP module](https://github.com/libtmux/libtmux-go/tree/8ea10fe820c3040ed58e1de8d8e13c3bcfffb887/mcp):

```console
$ go install \
    github.com/libtmux/libtmux-go/mcp/cmd/libtmux-mcp@v0.2.0
```

Make the Go installation directory available in the MCP client's `PATH`, or
set its command to the installed executable's absolute path. `GOBIN` selects
the installation directory; when unset, Go uses `bin` under its `GOPATH`.
Check the executable the client will launch:

```console
$ libtmux-mcp -version
```

The installed release reports `libtmux-mcp v0.2.0`. The
[complete SDK example](../../examples/inspect-sessions/) installs this same
release into a local `.tools` directory and supplies the client code.

## Choose a server

Give the agent a named server, so it stays away from your own sessions. Start
one on the socket `libtmux-docs` with a session for the agent to inspect:

```console
$ tmux -L libtmux-docs new-session -d -s work
```

A client using an `mcpServers` configuration can then launch an
inspection-only instance on that server with:

```json title="mcp.json"
{
  "mcpServers": {
    "tmux-go": {
      "command": "libtmux-mcp",
      "args": ["-socket-name", "libtmux-docs"],
      "env": {
        "LIBTMUX_TOOLSETS": "inspect"
      }
    }
  }
}
```

`-socket-name` takes the name given to `tmux -L`. For an absolute socket path,
use `-socket-path` instead; passing both flags fails startup. The executable
also reads `LIBTMUX_SOCKET` for a name and `LIBTMUX_SOCKET_PATH` for a path. A
flag wins over both variables, and the path variable wins over the name.

With no selector, tmux picks the server: the one `TMUX` names inside tmux,
otherwise its default socket, where your own sessions usually run. With the
default toolsets, an instance started that way can type into those sessions
and run commands there.

Use `-binary` or `LIBTMUX_TMUX_BIN` to select the tmux executable. If you set
`LIBTMUX_TMUX_CONFIG`, supply a nonempty absolute configuration path. Reconnect
after changing the socket, executable, configuration, or tool selection.

## Inspect the selection

Report the tools selected by the same executable, socket, and environment:

```console
$ LIBTMUX_TOOLSETS=inspect libtmux-mcp -tools -socket-name libtmux-docs
```

This command starts no tmux server. The result lists the tools and prompts a
server started now would advertise.
Without `LIBTMUX_TOOLSETS`, a server grants `inspect`, `manage`, and `execute`,
whether or not the socket already has a server. Read `tmux://capabilities`
through a connected client to inspect its frozen endpoint and tool selection.
The [tool-selection topic](../../topics/tool-selection/) explains how to add
individual tools and how exclusions affect batch operations.

## Diagnose startup

Run the doctor's check against the named server:

```console
$ libtmux-mcp -doctor -socket-name libtmux-docs
```

The report names the tmux version, the socket and what selected it, and the
number of sessions, windows, panes, and attached clients on that server. It
also says whether the caller runs inside a pane of that server, and whether
input may reach a pane a tmux client is viewing. The input tools refuse such a
pane with `pane is attended by a tmux client` unless the server starts with
`LIBTMUX_ALLOW_ATTENDED_INPUT=1`, which lifts that refusal and no other.
Use the same socket and binary options as the client's configuration. A shell
and an MCP client may have different `PATH`, locale, and socket variables.

If the client cannot start the executable, check its command path first. If
the process starts and exits before connecting, inspect stderr for an old tmux
binary, conflicting socket settings, invalid configuration paths, unknown
tools, malformed lists, or a `LIBTMUX_ALLOW_ATTENDED_INPUT` value other than
`1`. An explicitly empty toolset selects no tools; `none` is not a toolset
name.

Keep stdout reserved for MCP messages. A process waiting silently on stdin
can be healthy. When a client stops it with SIGTERM or SIGINT, the process
exits with status 0 and writes nothing to stderr.

## Shutdown and ownership

Closing the MCP transport ends its client connection. Do not use client
shutdown as proof that an application command stopped or an existing tmux
server was destroyed. The complete examples create and stop their own daemon,
with [separate cleanup deadlines](../../examples/inspect-sessions/#shutdown).

The `libtmux-docs` server keeps running after its clients disconnect. Stop it
when the agent no longer needs it:

```console
$ tmux -L libtmux-docs kill-server
```

The [launcher source](https://github.com/libtmux/libtmux-go/blob/8ea10fe820c3040ed58e1de8d8e13c3bcfffb887/mcp/cmd/libtmux-mcp/main.go)
handles configuration and startup. The [instance lifecycle](https://github.com/libtmux/libtmux-go/blob/8ea10fe820c3040ed58e1de8d8e13c3bcfffb887/mcp/instance_lifecycle.go)
closes client sessions and their scoped work.
