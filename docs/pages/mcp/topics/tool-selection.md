---
title: Choose the tools a client can call
description: Combine startup toolsets, exact names, and exclusions, then inspect the effective MCP surface.
port: go
product: mcp
sidebar:
  group: Topics
  order: 10
---

Tool selection is evaluated at startup. Only advertised tools can be called
directly. A selected batch tool can also invoke its permitted nested operations,
as described below. Changing the environment requires a new server process
and connection.

## Toolsets

`LIBTMUX_TOOLSETS` accepts a comma-separated selection:

| Toolset | Use it for |
| --- | --- |
| `inspect` | Read sessions, windows, panes, configuration, and terminal output. |
| `manage` | Rearrange and retitle sessions, windows, and panes that exist, set mouse and history options, and wait on or signal tmux channels. |
| `execute` | Create sessions, windows, and panes, respawn panes, send, paste, or synchronize terminal input, and run commands. |
| `teardown` | Kill sessions, windows, and panes, and clear pane scrollback. |

With no explicit selection, the server grants `inspect`, `manage`, and
`execute`, whichever socket it uses. `teardown` is never in that default; name
it in `LIBTMUX_TOOLSETS` to grant it.

A present but empty `LIBTMUX_TOOLSETS` selects no toolsets. An unset variable
uses defaults. There is no `none` sentinel. Leading, trailing, and interior
empty list items are errors, as are unknown names. Validate configuration
before reconnecting a client that depends on it.

## Exact tools and exclusions

`LIBTMUX_TOOLS` adds exact names after expanding toolsets.
`LIBTMUX_EXCLUDE_TOOLS` removes names last, even if another selection included
them. For a connected command-only client, the
[complete command example](../../examples/run-command/) uses an empty toolset
plus `LIBTMUX_TOOLS=run_shell_command`.

To allow session metadata without the rest of `inspect`, set these values in
the client's environment:

```json
{
  "LIBTMUX_TOOLSETS": "",
  "LIBTMUX_TOOLS": "list_sessions"
}
```

[`call_read_tools_batch`](../../tools/call_read_tools_batch/) has its own set
of permitted nested operations. Selecting that batch by name includes those
operations even when they are absent from top-level discovery. For example,
an empty toolset plus `LIBTMUX_TOOLS=call_read_tools_batch` exposes the batch
and its nested reads without exposing those reads as separate tools.

`LIBTMUX_EXCLUDE_TOOLS` also removes operations from the batch's advertised
schema and dispatch. Exclude an operation explicitly when it must be
unavailable through both paths. Inspect the batch schema before constructing
a request.

## Inspect the active selection

Read `tmux://capabilities` and compare it with the client's tool discovery.
The resource records the effective names, selection, connection provenance,
and a complete capability row for each tool. In `tools/list`, each tool's
`_meta` key [`com.git-pull.libtmux-mcp/capability`](https://github.com/libtmux/libtmux-go/blob/8ea10fe820c3040ed58e1de8d8e13c3bcfffb887/mcp/tool_manifest.go#L16-L18)
carries only the row's compact disclosure fields, such as `toolset` and
`processReach`. The resource is a startup snapshot. Use
[`list_sessions`](../../tools/list_sessions/) and
[`list_panes`](../../tools/list_panes/) for current topology.

The [selection resolver](https://github.com/libtmux/libtmux-go/blob/8ea10fe820c3040ed58e1de8d8e13c3bcfffb887/mcp/tool_surface.go)
and [capability catalog](https://github.com/libtmux/libtmux-go/blob/8ea10fe820c3040ed58e1de8d8e13c3bcfffb887/mcp/manifest_catalog.go)
define names, schemas, and expansion. The
[tool reference](../../tools/) describes individual arguments and results.

## Terminal input

Inspection can reveal terminal content and configuration. Input and execution
run with the tmux user's authority; choosing a socket does not confine a shell
command's effects to tmux. Choose the smallest useful selection for the task.

The input handlers also check the target's current mode and synchronized-pane
membership, and refuse a pane a tmux client is viewing unless the server
starts with `LIBTMUX_ALLOW_ATTENDED_INPUT=1`. A tool may require client
interaction before input is sent, or refuse a dead or unsuitable target. If
the client cannot complete the requested interaction, treat the tool error as
a failed operation; do not infer success from the tool being present in
discovery.

See the [input handlers](https://github.com/libtmux/libtmux-go/blob/8ea10fe820c3040ed58e1de8d8e13c3bcfffb887/mcp/capability_handlers.go)
and [input checks](https://github.com/libtmux/libtmux-go/blob/8ea10fe820c3040ed58e1de8d8e13c3bcfffb887/mcp/input_tools.go)
for the selected release's behavior.
