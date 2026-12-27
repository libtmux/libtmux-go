---
title: Runtime and configuration support
description: Runtime requirements and configuration boundaries for the Go workspace command.
port: go
product: workspace
sidebar:
  label: Runtime and configuration support
  group: "Reference"
  order: 30
tableOfContents: true
---

`tmux-workspace` is the Go command for loading and capturing tmux
workspaces. The [installation guide](../../guides/installation/) installs the
released command and runs a session on a private socket. The walkthroughs
require tmux 3.3a or newer. A daemon older than 3.3a is refused before any effect; see [tmux support](../../../../tmux/guides/tmux-support/).

## Runtime and execution

`go install` needs Go 1.26 or newer. Ordinary loading, capture, discovery,
conversion, import and search use native Go services.

Search uses Go regular expressions. `--regex-engine python` explicitly selects
the optional Python regex backend. Plugins, custom builders and `shell` need
tmuxp 1.74.0 in the interpreter selected by `TMUX_WORKSPACE_PYTHON`.

Extension append refuses a document containing `before_script`; native
scripted append remains supported. Inspect retained effects before retrying
extension failures.

The Go workspace library has a separate parser and builder contract. In
particular, its accepted fields and variable expansion differ from the CLI.

## Configuration and failure handling

Read [configuration](../../configuration/) for the CLI's fields. Unsupported
execution fields fail visibly; generic [conversion](../../cli/convert/)
preserves document values without proving that they can be executed.

Use [machine output](../output/) for automation and check both the process
status and any retained effects. Capture reads live tmux state; it cannot
recover original command arguments, scripts, comments or application state.

[Examples](../../examples/gallery/) provide complete starter documents. Their
pane commands can need additional applications and directories when adapted.
Use [library internals](../../internals/) for the programmatic builder.

[CLI source](https://github.com/libtmux/libtmux-go/blob/0bcfcf8e4bb6b7d387cfc237e01e4dcb48ae0358/workspace/CLI.md).
