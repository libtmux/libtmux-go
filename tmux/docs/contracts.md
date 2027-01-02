# tmux library contracts

What the `tmux` package promises beyond what the [README](../../README.md)
needs to get a first program running. Each section is the full text behind a
short bullet there. The package documentation, `go doc
github.com/libtmux/libtmux-go/tmux`, is the reference for every call.

## The tmux version check

The library needs Go 1.26 or newer and tmux 3.3a or newer, on a Unix host.
Before an operation reaches a daemon older than 3.3a, including unpatched 3.3,
it returns [`tmux.ErrVersionTooLow`][tmux-errversiontoolow] without sending the
requested operation; a plan leaves its operations skipped. A read-only version
probe may run first, unless the handle already carries a qualified daemon
version.

tmux release candidates are not supported: a feature can require one only until
its release ships, and a candidate such as `X.Y-rcN` ranks below `X.Y`, so the
3.3a floor refuses a candidate of 3.3a. See
[Release candidates](https://libtmux.org/tmux/guides/tmux-support/#release-candidates).

A tmux that names no release, such as OpenBSD's base tmux or a bare `master`
build, is refused too, and its error says the version is unrecognized rather
than too low. A tmux older than 3.2 cannot answer the check and is refused the
same way.

To fix it, upgrade tmux and restart its server, since a running daemon keeps
its version until it exits, or pin the previous libtmux-go release.

[`Server.Version`][tmux-server-version] and standalone `Cmd` calls with `-V` or
`-h` report the executable, not a daemon, and do not clear later operations.
The check relies on tmux's built-in commands, so a `command-alias` that
redefines one defeats it.

## Optional feature checks

Some operations need more than the 3.3a floor, or meet a defect in one release.
Each is refused with [`tmux.ErrVersionTooLow`][tmux-errversiontoolow] before
the requested operation is sent, and only on the releases that need it:

- Named buffer deletion or rename needs 3.4.
- Raw `split-window -p` is refused on 3.4 alone.
- Raw `break-pane` is refused on exact 3.7. Typed `BreakPane` with a name
  repairs it there.
- A window or session name holding a colon or period is refused on exact 3.7.
- Raw `select-layout` with an unparseable layout, an empty one, or `-o` is
  refused on 3.3a. A preset or a unique prefix of one, a classic layout string,
  and `-n`, `-p` and `-E` are sent.
- Raw `refresh-client` with `-l`, which asks a client for its clipboard, is
  refused below 3.6a. 3.3a exits the server for a client that has a terminal,
  and 3.4 through 3.6 exit it when that client leaves before its terminal
  answers. The typed `RefreshClient` request withholds the flag there instead.
- Owned control clients, connections and observations need 3.7.
- `NewPane` needs 3.7 and is refused as a whole below it.

The checks read the literal command, and resolve its name the way tmux does: an
alias such as `breakp` or `new`, or a unique prefix such as `break-p`, in any
item of a `;` list. They apply to `Server.Cmd`, `Connection.Call` and
`ControlClient.Call` alike.

tmux command strings nested in another command are not checked. That covers an
`if-shell` or `run-shell -C` command, and the body of a brace block. A command
there reaches tmux as written, so do not nest one this library would refuse.
Shell programs and the contents of configured aliases are not checked either.

The bullets above are examples, not the full set. The capability manifest
records every gate that names a tmux command: a command or whole API that needs
a release, and a command a release mishandles. The generated capabilities page
lists them.

Other gates stay out of the manifest. A flag that only one request field
needs, such as a popup, search or `display-message` option, is documented on
that field and follows [`UnsupportedPolicy`][tmux-unsupportedpolicy] where the
request is built: it warns and omits the flag, or fails with
`ErrVersionTooLow`. The minimum supported release, which every API shares, is
a floor and not a capability.

## Requirements by feature

To fix it, upgrade tmux and restart its server, or pin the previous release.
[The contract][contract-version] covers unrecognized versions and the calls
that skip the check.

Optional features have their own requirements:

| Operation | Required tmux |
| --- | --- |
| Ordinary subprocess operations, polling, workspace builds, MCP startup | 3.3a |
| Literal argv primitives (`program-argv`) | 3.3a |
| Named buffer deletion or rename; `CaptureToFile`; MCP `paste_text` staging | 3.4 |
| Foreground `RunShell` captured client output without `TargetPane` | 3.5 |
| Native raw `refresh-client -l`, the clipboard query | 3.6a |
| Owned control clients, connections, notifications, pane observations | 3.7 |
| Floating panes through `Window.NewPane` and `Pane.NewPane` | 3.7 |
| Native raw `break-pane` and unnamed typed `BreakPane` on exact 3.7 | 3.7a |
| Window and session names holding `:` or `.` on exact 3.7 | 3.7a |
| Native raw `select-layout` with an unparseable layout, or `-o`, on 3.3a | 3.4 |
| `Window.SelectLayout` with a layout in the JSON shape of `window_layout` | 3.8 |
| Owned literal programs through `Session.RunProgram` and `StartProgram` (`program-lifetime`) | 3.8 |

[`capabilities.json`](../../capabilities.json) is the full list: each entry names the
releases affected, the commands and APIs it covers, and whether the library
refuses or repairs the call. This table follows it.
`Server.Capabilities(ctx)` returns the feature metadata with support evaluated
against the connected daemon;
`Server.Capability(ctx, id)` selects one row. Neither query starts a missing
server. Discovery is a snapshot: each operation still checks and fences its
own daemon before effects. A connection keeps the daemon qualified at attach;
its commands cannot switch to a replacement at the same socket. Public feature
rows do not include the separate workaround registry.

On exact 3.7, typed `BreakPane` with an explicit name retains its naming repair.
The restriction does not affect older supported versions. Raw percentage
`split-window -p` is refused only on tmux 3.4, where its percentage behavior
is defective; typed percentage requests retain their `-l N%` repair. Direct named
`paste-buffer -d -b` retains tmux's exact lookup semantics on 3.3a. Raw `Cmd`
returns native client output and does not promise capture of nested shell-job
stdout. Background, pane-targeted, and `AsTmuxCommand` requests retain their
native semantics and individual flag requirements.

These checks cover library operations, plans, staging, and literal argv command
items in flat batches, whether sent through `Server.Cmd`, `Connection.Call` or
`ControlClient.Call`. tmux command strings nested inside another command, such
as `if-shell` bodies, `run-shell -C`, brace blocks and key bindings, are not
checked, so do not nest a command this library would refuse. The commands at
stake, and what tmux does with each:

- `break-pane` without `-n` exits the server on exact 3.7; 3.7a survives. On
  exact 3.7, name every nested or key-bound `break-pane`, or upgrade to 3.7a.
  A direct raw `break-pane` is refused there even with a name; use
  `Pane.BreakPane` with one.
- `select-layout` with an invalid layout string exits the server on 3.3 and
  3.3a. 3.4 answers "invalid layout".
- `refresh-client -l` exits the server below 3.6a when a client is attached. On
  3.3a it exits at once when the client's terminal has the `Ms` clipboard
  capability, such as `xterm-256color` or `tmux-256color`; on 3.4 to 3.6 it
  exits when the client leaves before answering.
- `delete-buffer -b NAME` and `set-buffer -b NAME -n` on a name that does not
  exist act on the newest buffer instead, silently, below 3.4.
- `split-window -p` on 3.4, and `:` or `.` in session and window names on exact
  3.7, make tmux answer with an error and change nothing.

Shell programs and configured alias contents retain native semantics. Control
startup pins the qualified Unix socket in a private directory before `-C`; it
fails if the filesystem cannot hard-link that socket. The carrier is removed
once the client is registered.

## Waiting for a program to exit

Unpatched tmux builds before 3.6 linked with `libutempter` can leave a pane's
exit status unset until another child exits. [`Running.Wait`][tmux-running-wait]
asks tmux to reap again and can return
[`ErrOutcomeUnrecorded`][tmux-erroutcomeunrecorded] if the outcome stays
unavailable. Use tmux 3.6+ or a build with the
[upstream fix](https://github.com/tmux/tmux/commit/fa5f3cef3d651b0eb9abfa77fc37ccade81679b5).

Ubuntu 24.04 arm64's tmux package `3.4-1ubuntu0.2`, linked to
`libutempter.so.0`, reproduces the delay with the installed terminal-accounting
helper. Run the regression from the repository root as an ordinary host user.

```console
$ LIBTMUX_TEST_TMUX=/usr/bin/tmux go test -count=30 -v \
    -run '^TestCommandWaitRecordsRetainedPaneStatus$' \
    ./tmux/internal/integration
```

`dead pane still without status before Wait: true` identifies a delayed
outcome. The test requires exit status 17 in every run. For the working
control, set `LIBTMUX_TEST_TMUX` to a tmux 3.8 executable.

## Waiting for pane text

[`Pane.WaitForText`][tmux-pane-waitfortext] polls on every supported release
and never opens a control client. [`PaneObservation.WaitFor`][tmux-paneobservation-waitfor]
is the push-based wait and needs 3.7.

- Each read is one tmux invocation of the visible screen only, never history.
  Text that has scrolled off is not seen. Reading history stalls the owner's
  server for the length of the read, since tmux serves one command at a time.
- `capture-pane -p -J` joins wrapped rows, so text may straddle the wrap
  column. Trailing spaces are trimmed before matching, so text that ends in a
  space, such as a `$ ` prompt, never matches.
- The same invocation runs `run-shell -C` with a marker made of a fixed prefix
  and random hex, formatted with the pane id and the dead flag. tmux refuses
  the marker as an unknown command and reports it on stderr with the formats
  expanded, so the invocation exits 1 even when it worked. The exit code is
  ignored. A read counts only when the marker is present and the capture ends
  in a newline. `run-shell -C` runs no hook; `display-message`, `list-panes`
  and `show-options` do, so none is used for liveness.
- The text is matched before the marker is acted on, so a complete read of a
  pane that has since died still matches.
- A pane kept by `remain-on-exit` ends the wait as `PaneExited`. A pane that
  no longer exists, or a capture that cannot find its pane, window or session,
  ends it as `PaneGone`. A server that is not running, or exits during the
  wait, ends it as `ServerGone`, with no grace period, including when another
  stopped client keeps the dying server answering `server exited
  unexpectedly`. Any other answer is an error and not a verdict.
- The wait is level-triggered. Text already on screen matches at once and sets
  `MatchedAtEntry`. A shell's echo of a typed command that contains the text
  matches too, so match on what the command prints. `PaneObservation.WaitFor`
  differs: it reports only output after its baseline.
- A poll sees the final state of text a program overwrote with a carriage
  return, where the control stream shows every state.
- Text printed before a full-screen program started is not on the screen
  being captured, which is the alternate screen while the program runs.
- Every read runs the owner's `after-capture-pane` hook, and a hook that
  prints adds its output to the captured text.
- The first read comes before the first interval, so a deadline shorter than
  the interval still gets one read. A deadline or cancel returns `ctx.Err()`
  with the text of the last complete read.

[contract-version]: #the-tmux-version-check
[tmux-errversiontoolow]: https://libtmux.org/go/reference/tmux-errversiontoolow/
[tmux-server-version]: https://libtmux.org/go/reference/tmux-server-version/
[tmux-running-wait]: https://libtmux.org/go/reference/tmux-running-wait/
[tmux-erroutcomeunrecorded]: https://libtmux.org/go/reference/tmux-erroutcomeunrecorded/
[tmux-unsupportedpolicy]: https://libtmux.org/go/reference/tmux-unsupportedpolicy/
[tmux-pane-waitfortext]: https://libtmux.org/go/reference/tmux-pane-waitfortext/
[tmux-paneobservation-waitfor]: https://libtmux.org/go/reference/tmux-paneobservation-waitfor/

## Literal managed programs

### Arguments, PATH, and placeholder

`Session.StartProgram` and `RunProgram` take an executable and argument slice.
Arguments are copied before I/O. Empty arguments, whitespace and shell syntax
remain data; NUL and an empty executable fail before window creation. The
executable runs in the requested directory and environment. Because
`StartProgram` launches through a control client attached to the session,
`PATH` in `RunOptions.Environment` overrides the session's `PATH`
([`spawn.c` at 3.8][tmux-38-spawn-path],
[`execvp` after `environ_push`][tmux-38-spawn-exec]). By contrast,
`Session.Start` and `Run` on an unbound subprocess server use an unattached
client, so tmux replaces `PATH` with that client's `PATH`. A singleton uses
`/bin/sh` (or `sh` resolved from `PATH` when `/bin/sh` is absent) with a fixed
positional `exec` script; the executable remains a positional argument and
becomes the pane process. Resolving a leading-dash singleton may give it a
resolved path as `argv[0]`; a custom `argv[0]` is not supported. Application
argv never becomes shell source. Setup uses a placeholder command and tmux's
inherited window geometry.

`Start` and `StartProgram` first make a window whose command is `cat` with a
random name for this start. tmux's reply ends with a trailing `|END` sentinel
so truncated replies are rejected. Because a user's hook can print the same
line for another pane even when tmux refused the window, every setup command
(`remain-on-exit`, `remain-on-exit-format`, compatibility `pipe-pane`,
`pane-died` hook, launch `respawn-pane`, and failed-start cleanup) runs only
if tmux finds that `cat` command and the process ID from the reply in the
pane. At launch, `processReceipt` captures `#{pane_pid}` and
`#{pane_start_command}|END` in the same command group as `respawn-pane`; if a
subsequent refresh sees a different command or live PID, `Start` returns
`ErrProgramReplaced` without touching the replacement. A start that tmux
refused returns no `Running` and touches no pane. If the start's own line is
lost, it cannot tell which window it made, and leaves it.

### Ownership and generation checks

These methods require `program-lifetime`, qualified on tmux 3.8. Retention and
exit signaling are armed before launch. Launch and a pending `pane-created`
event waiter share one daemon command group. A later respawn consumes that
waiter. Pane removal, termination and keyboard input consume the still-pending
waiter in the same command group as the operation, so a client-side check does
not authorize a later effect. `program-argv` records the independently
available literal-argument primitive at the supported core floor; it alone
does not enable these owned entry points. Existing `Run` and `Start` keep
their shell-string behavior and requirements.

The owner holds a control client until `Wait` finishes or ownership is lost.
Input and termination open a second witness before consuming the first.
The reply must confirm that consumption and the second witness must still
be pending. If dispatch leaves continuity uncertain, later operations return
`ErrProgramReplaced`. Like other control clients, it needs a filesystem that
can hard-link the tmux socket. Final capture stages through a private file
that the daemon can write and this process can read; hook messages cannot
become application output. A connection-bound owner uses exclusive clients
rather than shared lanes, so waiting cannot occupy the lane needed for input
or `Kill`. Closing the connection ends observation; it does not prove
application exit.

`ErrProgramReplaced` reports respawn, placement change or lost lifetime
observation. Once `Running` reports `ErrProgramReplaced` from `Wait`, `Kill`,
or cleanup, that state persists on the handle so later calls keep refusing and
leave the replacement alone. For a `Start` or `Run` command, `Wait` also
returns it if another client respawned the pane before `waitForExit` noticed
exit or between status read and capture (including a replacement that exits in
the same second), and leaves the pane. Owned input and destructive operations
refuse and preserve the replacement. Once `Wait` releases the witness, input
authority is gone. A partial `Running` may accompany a launch error; an owning
run's partial result names its intended pane when known. Inspect that pane
before manual recovery, and use an explicit `WindowName` when an uncertain
creation must be found by name. Unknown dispatch is not retried. A dropped
handle or crashed controller does not clean up the application: keep ownership
reachable and call `Kill` followed by `Wait`. Shutting down a disposable tmux
server also closes PTYs; it does not guarantee that HUP-ignoring applications
have exited.

### Cleanup and Kill

A canceled `Wait` leaves the owner available for another wait. `RunProgram`
attempts bounded pane cleanup after a failed startup or an interrupted wait
before completion, regardless of `Keep`. Once completion starts, `Keep`
retains the pane. For `Start` and `Run`, completion runs on
`context.WithoutCancel(ctx)` with no library-chosen timeout, so reading the
outcome or removing the pane never kills a client ahead of the caller's
deadline (preventing the printing-hook crash on tmux before 3.8). Managed
programs (`StartProgram` / `RunProgram`, tmux 3.8+) keep a 10-second completion
bound and 2-second cleanup bounds so a hung capture still releases the witness
client. Completion releases observation even
if capture or pane removal fails. A removal error names the pane and
accompanies the primary error. An application may survive closing the pane's
terminal if it ignores terminal hangup. Use `StartProgram`, explicit `Kill`,
and `Wait` to observe the main process's exit. Both `StartProgram` and
`Start`/`Run` cleanup remove only the run's own pane via `kill-pane`,
preserving user panes joined or added to its window; the window disappears when
its last pane is removed. `Running.Wait` returns a recorded exit status or
signal even while a nonstop-writing background child keeps `pane_dead=0`,
except while a user's `pipe-pane` is still draining (`pane_pipe=1` and
`pane_dead=0`), where it waits up to 30 seconds without a deadline or a dynamic
margin before the caller's deadline. `Running.SendKeys`, `SendKeySequence`,
`Enter` and `Writer` preserve input ownership. Client key-table routing is
rejected. Each writer chunk and `Enter` has its own admission; a whole write is
not atomic. `Running.Pane` exposes the raw object for observation, resizing and
deliberate unmanaged operations; its input methods bypass generation admission.
Geometry changes after launch do not alter what the application saw at startup.

`Kill` dispatches SIGKILL to the process group whose ID tmux reported when it
started the program. The signal job compares the pane tmux resolved with the
owned pane's ID, because `run-shell` lets a missing target fall back to an
attached client's active pane ([`cmd-run-shell.c` at 3.8][tmux-38-run-shell],
[`format.c` at 3.8][tmux-38-format-active]), and compares the process ID that
pane prints with the recorded one. From tmux 3.8 a pane prints no process ID
once its program closed its terminal
([`format.c` at 3.8][tmux-38-format-pid]), and the recorded ID may by then
belong to another process. There the job signals only a child of the tmux
server, which it reads from `/proc` or, without one, from `ps`. Otherwise
`Kill` signals nothing. It returns an error if tmux reported no process ID at
the start, which can happen to a program that closes its terminal at once when
the server has an `after-list-panes` hook.

### Failure and state summary

| Situation | `StartProgram` / `Running` | `Start` / `Run` | Pane or window |
| --- | --- | --- | --- |
| Start refused by tmux (even with `command-error` printing another pane) | `nil, err` | `nil, err` | None created; foreign panes untouched |
| Start's own reply line is lost | `nil, err` | `nil, err` | Created window left (cannot be identified safely) |
| Respawned or emptied (`respawn-pane -E`, 3.8a+) before read | `ErrProgramReplaced` | `ErrProgramReplaced` (up to 30 s late when emptied) | Replacement left alone |
| Respawned between status read and capture (incl. same second) | `ErrProgramReplaced` | `ErrProgramReplaced` | Replacement left alone |
| Owned pane gone when `Kill` runs | `ErrProgramReplaced` | `nil` (no-op) | Other panes untouched |
| No PID reported at start when `Kill` runs | error (unknown PID; no exported sentinel in this release) | error (unknown PID; no exported sentinel in this release) | Nothing signalled |
| Canceled `Wait` | `context.Canceled`; handle stays usable | `context.Canceled`; `Run` removes pane | `Start` leaves pane for retry |

### Output and screen contract

Each final capture uses a private buffer and an owned mode-0700 directory.
Cleanup removes that directory after success or failure. A late daemon write
cannot recreate the removed parent directory with looser permissions. Cleanup
failures include their path through `os.PathError` for manual recovery.

Stdout and stderr share one terminal. `RunResult.Lines` is tmux's final
rendered screen with bounded history (`history-limit`, 2000 by default), not a
byte transcript: colour and SGR attributes are stripped, wide and combining
cells and tabs follow tmux's cell grid, wrapped lines are joined, trailing
spaces are trimmed, and bytes that are not valid UTF-8 are passed through as
tmux stored and rendered them. Missing history is not recoverable from it,
output printed immediately before exit can be missing, and removing the pane
cuts any unread output still waiting for a user's `pipe-pane` command.
`StreamTo` retains its late-subscription/exit gap and connection-route
restriction. For interactive feedback, open `Pane.OpenObservation` before
triggering output, keep its byte stream separate from the final screen, and
close it independently of the program owner. A missing executable can appear
as a nonzero application result; the API has no separate exec-error channel.

### Limits

- `Kill` runs asynchronously. Outside the guarantee: kernel PID reuse during
  placeholder replacement, reuse of the program's ID for another child of the
  tmux server (such as a process of any pane, a popup or a `pipe-pane`
  command), reuse while a descendant outside the group keeps the terminal
  open, reuse between the job's check and its signal, descendants that leave
  the group, and deliberate witness/receipt forgery by another tmux
  controller.
- Native queue serialization protects ordinary command interleaving; terminal
  ownership is not filesystem, network or privilege confinement.
- Pane cleanup closes its terminal and does not attest that every descendant
  has exited.
- On tmux before 3.8 (starting at 3.5), cancelling or timing out any client
  from the caller's side while a user's `after-<command>` hook runs a
  `run-shell` job that prints or exits non-zero ends the tmux server. Reading
  completion and removing the pane run without a library-chosen timeout so
  normal calls never trigger this crash.
- Program tests run on Linux; macOS is best-effort and not continuously
  exercised.

[tmux-38-spawn-path]: https://github.com/tmux/tmux/blob/3.8/spawn.c#L418-L422
[tmux-38-spawn-exec]: https://github.com/tmux/tmux/blob/3.8/spawn.c#L544-L552
[tmux-38-run-shell]: https://github.com/tmux/tmux/blob/3.8/cmd-run-shell.c#L51
[tmux-38-format-active]: https://github.com/tmux/tmux/blob/3.8/format.c#L7015-L7020
[tmux-38-format-pid]: https://github.com/tmux/tmux/blob/3.8/format.c#L2580-L2585
