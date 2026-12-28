---
title: "Go workspace builder behavior"
description: "Internal configuration, application, and failure contracts of the Go workspace builder."
port: go
product: workspace
sidebar:
  group: Internals
  label: Topics
  order: 1
tableOfContents: true
---

`Parse` rejects unknown fields and gathers validation problems with their
source lines. Parse and validation failures match `ErrInvalidWorkspace`.
Errors from tmux while building use the core tmux package's error categories.

## Connection ownership

Below tmux 3.7, `Build` creates the first session and runs every later step
as an ordinary subprocess command. Otherwise it holds a temporary control
connection during construction and closes it before returning an ordinary
session handle. When no server is running yet, as on a new private socket, an
ordinary detached command creates the first session and the connection
attaches to it afterwards; on a running server, the connection's own client
creates it. That connection is a tmux client while it exists: it appears in
client listings, changes attachment counts, and can trigger client hooks.

`BuildInto` uses a session supplied by the caller, through that session's
transport, and opens no connection of its own. A caller that opened a
connection for the session owns it and closes it. `InitialSessionRequest` lets
you create the initial session with the workspace's settings before populating
it.

A returned session from creation does not contain a fresh graph of relations.
Take a server snapshot or use the search operations to inspect the windows
and panes that were built.

## Failures and directories

Building is not transactional. Earlier objects remain if a later operation
fails. Check both the returned session and the error, then decide whether to
inspect or remove the partial session. `Build` and `BuildInto` check each
window's layout against the selected tmux and that window's pane count before
they change anything.

A missing `start_directory` may make tmux start the pane in its home directory
without failing. `Workspace.MissingDirectories` reports absent paths before
construction; callers decide whether that is an error or something setup
commands will resolve.

## Format differences

Plugin declarations and `before_script` are rejected. `${VAR}` interpolation is
not performed before building; render such configuration yourself if needed.
`sleep_before` and `sleep_after` are seconds and pause construction between
command deliveries.

Environment entries at every configuration level are written to the session.
If several entries set the same name, the last value remains for later
processes. Global options are applied after the first session exists, so its
first window cannot inherit options that were set later.

[Workspace contracts](https://github.com/libtmux/libtmux-go/blob/735dce45386e2c4c01d82c43514e7cf08ef287ac/workspace/docs/contracts.md)
