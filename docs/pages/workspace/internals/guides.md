---
title: "Use the Go workspace builder"
description: "Use the Go workspace builder from application code."
port: go
product: workspace
sidebar:
  group: Internals
  label: Guides
  order: 2
tableOfContents: true
---

Use `Parse` to validate YAML, then `Build` to create the described session.
Start in a Go module and add the workspace dependency:

```console
$ go get github.com/libtmux/libtmux-go/workspace@v0.2.0
```

The module file then requires the workspace module at v0.2.0, which needs Go
1.26 and the core module, libtmux-go v0.2.0. tmux must be available for
construction.

## Parse before building

The [executable examples](../examples/) provide a complete program-shaped test
with imports, a deadline, a dedicated socket, and cleanup. Its central calls
are `workspace.Parse(document)` followed by
`workspace.Build(ctx, server, described)`.

Save a description like this as `project.yaml`:

```yaml
session_name: project
windows:
  - window_name: editor
    panes:
      - shell_command: echo ready
  - window_name: tests
    panes:
      - shell_command: echo ready
```

Read the file with `os.ReadFile` and handle that error before parsing. Handle
parse errors before opening a server. If a build fails, retain its returned
session handle long enough to inspect or clean up any partial result.

<a id="retain-a-connection"></a>

## Build into an existing session

Choose `BuildInto` when the application creates the session itself. Call
`described.InitialSessionRequest`, create the session with that request, then
pass the session to `BuildInto`, which uses the session's server and transport
and opens no connection of its own.

Below tmux 3.7, `Server.NewSessionConnection` returns `ErrVersionTooLow`, so
create the session with `Server.NewSession` and pass the session it returns;
`BuildInto` then runs each step as a tmux subprocess. From tmux 3.7,
`NewSessionConnection` creates the session with a connection the application
keeps. Pass `BuildInto` the session from `connection.Session()`, which is bound
to that connection. The `Session` value `NewSessionConnection` returns beside
the connection is not bound, so a build over it runs each step as a subprocess
while the connection sits idle. Close the connection when the caller is done;
`BuildInto` does not take ownership of it.

## Inspect the result

Use `Session.SearchWindows` or a fresh server snapshot to inspect membership. Do not
expect the handle returned by a creation call to contain populated relations.
Review missing working directories before building if falling back to the
home directory would make the workspace run in the wrong location.

[Complete build examples](https://github.com/libtmux/libtmux-go/blob/735dce45386e2c4c01d82c43514e7cf08ef287ac/workspace/example_test.go); [Module requirements](https://github.com/libtmux/libtmux-go/blob/735dce45386e2c4c01d82c43514e7cf08ef287ac/workspace/go.mod).
