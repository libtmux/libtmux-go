---
title: "Go workspace builder API"
description: "Internal reference for the Go workspace builder and configuration APIs."
port: go
product: workspace
sidebar:
  group: Internals
  label: API
  order: 4
tableOfContents: true
---

The `workspace` module takes core `tmux.Server` and session handles. Parsing
is independent of a running server; building takes a context for deadlines
and cancellation.

## Parse configuration

[`Parse`](./workspace-parse/) reads YAML into a
[`Workspace`](./workspace-workspace/). Its errors match
`ErrInvalidWorkspace`. Inspect the individual diagnostics to locate unknown
keys or invalid values.

[`Window`](./workspace-window/),
[`Pane`](./workspace-pane/), and
[`Command`](./workspace-command/) let applications construct the
same data in Go. `Bool` preserves tmuxp's supported boolean spellings.

## Build a session

[`Build`](./workspace-build/) creates the initial session and builds the
rest of the workspace into it. Below tmux 3.7 it runs each step as a
subprocess; otherwise it owns a temporary control connection for the duration
of construction. It returns a session and an error; a non-nil error can
accompany a partial session.

[`BuildInto`](./workspace-buildinto/) populates a supplied session
and preserves the caller's connection ownership.
`Workspace.InitialSessionRequest`
produces the initial request for that workflow.

## Inspect before and after

`Workspace.MissingDirectories` reports working directories absent on the
current machine. It does not make them validation errors. After construction,
inspect live state through the core API rather than reading relations from
the creation handle.

[Build contracts](https://github.com/libtmux/libtmux-go/blob/735dce45386e2c4c01d82c43514e7cf08ef287ac/workspace/builder.go); [Configuration contracts](https://github.com/libtmux/libtmux-go/blob/735dce45386e2c4c01d82c43514e7cf08ef287ac/workspace/workspace.go).
