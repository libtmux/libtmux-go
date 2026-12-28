---
title: tmux MCP server for Go
description: Connect an MCP client to tmux and read structured results from complete Go programs.
port: go
product: mcp
sidebar:
  label: Overview
  order: 0
cards:
  - label: Connect a client
    href: guides/connect-client/
    body: Install the executable, select a socket, and diagnose startup.
  - label: Tool selection
    href: topics/tool-selection/
    body: Choose toolsets, individual tools, and exclusions.
  - label: List sessions
    href: examples/inspect-sessions/
    body: Run a complete SDK client against its own tmux server.
  - label: Run a command
    href: examples/run-command/
    body: Check command completion, exit status, and captured output.
  - label: Install
    href: '#install'
    body: Point an MCP client at this server.
  - label: Tools
    href: ./tools/
    body: Every MCP operation, with its arguments and results.
  - label: Guides
    href: ./guides/
    body: Install the command and diagnose its connection.
  - label: Topics
    href: ./topics/
    body: Toolsets, command waits, and capability discovery.
  - label: Examples
    href: ./examples/
    body: Complete client programs and their setup.
  - label: Language API
    href: ./reference/
    body: Embedding and implementation types.
---

[`github.com/libtmux/libtmux-go/mcp`](https://github.com/libtmux/libtmux-go/blob/8ea10fe820c3040ed58e1de8d8e13c3bcfffb887/mcp/README.md)
is a separate Go module that exposes
tmux through MCP. Its executable is `libtmux-mcp`. Installing the core
tmux module does not install this server or its protocol dependencies.

The server requires Go 1.26 or newer to build and tmux 3.3a or newer to run. A daemon older than 3.3a is refused before any effect; see [tmux support](../../tmux/guides/tmux-support/).
The MCP client launches `libtmux-mcp` and exchanges messages over stdin and
stdout. The server selects one tmux endpoint and its offered tools at startup.
Reconnect after changing that configuration.

Read `tmux://capabilities` for the effective startup selection. The
[Workspace Manager](../workspace/) is a separate module; the current MCP
catalog does not include a workspace-file operation.

[Module contract](https://github.com/libtmux/libtmux-go/blob/8ea10fe820c3040ed58e1de8d8e13c3bcfffb887/mcp/README.md)
