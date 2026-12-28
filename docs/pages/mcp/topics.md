---
title: Go MCP topics
description: Choose tools, inspect the pinned endpoint, and interpret command completion and output.
port: go
product: mcp
sidebar:
  label: Overview
  group: Topics
  order: 1
cards:
  - label: Tool selection
    href: tool-selection/
    body: Combine toolsets, exact tool names, and exclusions at startup.
  - label: Waits and output
    href: waits-and-output/
    body: Distinguish tool errors, exit status, timeouts, and incomplete output.
---

The server selects one tmux endpoint and freezes its offered tools at startup.
These choices determine what the connected client can call.

## Select tools

Use `inspect` for hierarchy and terminal reads, `manage` to rearrange what
exists, `execute` to create sessions, windows, and panes and to send input and
run commands, and `teardown` to kill them or clear scrollback. [Tool
selection](tool-selection/) explains defaults, individual names, exclusions,
and the distinction between missing and failing tools.

## Observe a command

[`run_shell_command`](../tools/run_shell_command/) waits for a bounded command
and reports completion separately from its exit status and captured output.
A timeout does not establish that the command stopped. Read
[Waits and output](waits-and-output/) before deciding whether to submit more
input to that pane.

## Resources and prompts

`tmux://capabilities` reports the startup endpoint and effective tools, and
its payload does not change while the server runs. The other resources read
the live server through one tool each, and each appears only when its tool is
selected:

- `tmux://sessions`, through `list_sessions`
- `tmux://sessions/{session_id}`, through `get_session_info`
- `tmux://windows/{window_id}`, through `get_window_info`
- `tmux://panes/{pane_id}`, through `get_pane_info`
- `tmux://panes/{pane_id}/content`, through `capture_pane`

The prompts `run_and_wait`, `diagnose_failing_pane`, `interrupt_gracefully`,
and `build_dev_workspace` are message templates a client offers its user. Each
is listed only when every tool it uses is selected. The server offers no
detached job handles. The
[module contract](https://github.com/libtmux/libtmux-go/blob/8ea10fe820c3040ed58e1de8d8e13c3bcfffb887/mcp/README.md)
describes the resources, prompts, and capability metadata.
