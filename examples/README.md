# Examples

Runnable examples, one per topic. `byte-streams` writes a gzip archive in your
temporary directory and prints its path.

They live in the repository rather than the module you install, so run them
from a clone:

```console
$ git clone https://github.com/libtmux/libtmux-go.git
```

```console
$ cd libtmux-go
```

```console
$ go -C examples run ./quickstart
```

Every page of a program shows its output, and a test compares that output
with what the program prints, on every supported tmux.

## Start here

| Example | Shows | Read it for |
| --- | --- | --- |
| [`quickstart/`](quickstart/) | Run a command in tmux and print its screen and exit status | The shortest path from nothing to a pane running your command |
| [`lifecycle/`](lifecycle/) | Adoption, discovery, find-or-create, cleanup errors | Owning remote resources on a disposable endpoint |
| [`layout/`](layout/) | Apply a horizontal layout to two panes | Read back the pane widths |
| [`object-model/`](object-model/) | Records, not live handles: what a rename returns, and a lookup that finds nothing | Why a rename hands back a new record, and how a lookup that finds nothing is reported |
| [`testing-a-program/`](testing-a-program/) | A whole `go test` file that runs a program in a pane and waits for its answer | The shape of a whole test file: `TestMain`, a pane, a typed line, and a wait for the answer |

## Find things

| Example | Shows | Read it for |
| --- | --- | --- |
| [`filter-query/`](filter-query/) | List sessions, filter one read in Go, or let tmux filter | The two ways to ask tmux a question, and what each costs |
| [`queries/`](queries/) | One read of the server, asked many things with `tmuxq` | Asking one read many questions, with each filter shape `tmuxq` takes |
| [`any-slice/`](any-slice/) | The `tmuxq` helpers on a slice of your own, with no tmux | `tmuxq` on a type of your own, with no tmux installed |
| [`snapshot-browser/`](snapshot-browser/) | Walk sessions, windows, and panes from one read | Walking sessions, windows and panes without re-querying |

## Drive panes

| Example | Shows | Read it for |
| --- | --- | --- |
| [`run-to-completion/`](run-to-completion/) | `os/exec` for a program that needs a terminal, and a command stopped midway | A nonzero exit as a result, and stopping a command that is still running |
| [`pane-io/`](pane-io/) | Type into a pane and wait for its answer; read a pane as an `io.Reader` | Typing a line and scanning the reply with the standard interfaces |
| [`byte-streams/`](byte-streams/) | Move a payload in and a scrollback out with no quoting and no temporary file | Why a payload goes in through a buffer instead of the keyboard |

## Change and watch tmux

| Example | Shows | Read it for |
| --- | --- | --- |
| [`option-hook-editing/`](option-hook-editing/) | Read and write tmux options and hooks by their Go names | A wrong value being a compile error instead of a complaint from tmux |
| [`environment/`](environment/) | What tmux passes to the processes it starts | Setting a variable for a session, and finding which pane a program runs in |
| [`window-rename/`](window-rename/) | Rename a window and read back its new name | Preserve the window ID across a rename |
| [`window-move/`](window-move/) | Move a window between sessions | Confirm its new session and index |
| [`planned-build/`](planned-build/) | Record commands, read the plan, then send it in fewer tmux invocations | Naming a pane before it exists, and reading a plan before it runs |
| [`fast-path/`](fast-path/) | A plain server beside an owned connection | Plain and connected reads, plus their exact-capture boundary |
| [`control-mode-subscribe/`](control-mode-subscribe/) | Hear what tmux does as it happens, and subscribe to a value | Watching what tmux says on its own |

## In the other modules

These live beside the modules they show, because each needs that module's
dependencies:

| Example | Shows | Read it for |
| --- | --- | --- |
| [`workspace/examples/build-workspace`](../workspace/examples/build-workspace) | Build a tmuxp-style workspace and print what tmux made of it | Building a workspace from a string, and reading back what tmux made of it |
| [`mcp/examples/agent-workflow`](../mcp/examples/agent-workflow) | Drive the tmux MCP server the way an agent does | The loop an agent runs: find its own pane, make room, start work, wait, and read back |

## Which tmux they reach

The programs use an empty configuration when starting tmux. A temporary
`SocketPath` gives the example its own server. A fixed `SocketName` can select
an existing server. For example, `planned-build` creates a session named
`libtmux-planned` and removes that session on exit. `option-hook-editing` changes the
global `status` option and `client-attached` hook on the selected server.
Set `TMUX_TMPDIR` to a fresh directory to isolate a named-socket run.

- `any-slice` needs no tmux, and `testing-a-program` is a test, which runs in a
  server the test harness owns.

The examples need tmux 3.3a or newer on `PATH`; `any-slice` needs none.
`byte-streams`, `control-mode-subscribe`, `fast-path` and `pane-io` need tmux 3.7
for their control connections or observations. `run-to-completion` needs tmux
3.8 for program-generation ownership.

## Testing them

The tests run on sockets of their own, so they reach neither your tmux nor the
one the examples use when you run them:

```console
$ go -C examples test ./...
```

The documentation supervisor builds example test binaries with `go test -c`.
It supplies `LIBTMUX_ARENA_DESCRIPTOR`, `LIBTMUX_ARENA_ARTIFACT`,
`LIBTMUX_SOCKET_PATH` and `LIBTMUX_TMUX_BIN` when it runs a selected example.
The test checks the descriptor and daemon before running, cleans up its own
session, then verifies the daemon and challenge before printing
`LIBTMUX_ARENA_EVIDENCE=`.

They are a module of their own, so an example's dependency never reaches the
library's `go.mod`. [CONTRIBUTING.md](../.github/CONTRIBUTING.md#generated-documentation)
says how the pages quote the programs.

## See also

| | |
| --- | --- |
| [`../README.md`](../README.md) | Start here |
| [`../tmux/`](../tmux/) | How the library is shaped |
| [`../tmux/tmuxtest/`](../tmux/tmuxtest/) | Testing a program in a real tmux |
