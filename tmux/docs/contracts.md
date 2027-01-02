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
| Named buffer deletion or rename; `CaptureToFile`; MCP `paste_text` staging | 3.4 |
| Foreground `RunShell` captured client output without `TargetPane` | 3.5 |
| Native raw `refresh-client -l`, the clipboard query | 3.6a |
| Owned control clients, connections, notifications, pane observations | 3.7 |
| Floating panes through `Window.NewPane` and `Pane.NewPane` | 3.7 |
| Native raw `break-pane` and unnamed typed `BreakPane` on exact 3.7 | 3.7a |
| Window and session names holding `:` or `.` on exact 3.7 | 3.7a |
| Native raw `select-layout` with an unparseable layout, or `-o`, on 3.3a | 3.4 |
| `Window.SelectLayout` with a layout in the JSON shape of `window_layout` | 3.8 |
| Owned literal programs through `Session.RunProgram` and `StartProgram` (`program-owned`, `program-argv`) | 3.8 |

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

`Session.StartProgram` and `Session.RunProgram` run an executable with a literal
argument slice inside a pane the call owns. Both require `program-owned` (tmux
3.8). `program-argv` lists the same two APIs and reports supported from 3.8,
because no other method takes a literal argv. Existing `Run` and `Start` keep
their shell-string behavior and requirements.

### Terms

- **Birth receipt**: the marker-prefixed line `new-window` prints with the
  original window ID, pane ID, placeholder PID, and indices before hooks run.
  Setup, launch, and failed-start cleanup check that receipt in the daemon
  queue so a hook selecting or adding another pane cannot transfer ownership.
- **Witness**: a control client parked on `wait-for -E` for the owned pane's
  `pane-created` event. A later respawn consumes that waiter.
- **Generation admission**: consuming the still-pending witness in the same
  daemon command group as pane removal, termination, or keyboard input, so a
  client-side check does not authorize a later effect on a replacement.

### Arguments and launch

Arguments are copied before I/O. Empty arguments, whitespace, shell syntax,
an escape byte, and bytes that are not valid UTF-8 stay literal data. An empty
executable or a NUL byte fails before window creation.

- The executable resolves on the `PATH` of the environment tmux gives the pane,
  which `RunOptions.Environment` can set, in the requested working directory.
- Two or more operands pass straight to `execvp`; application argv never
  becomes shell source.
- An executable without arguments starts through `/usr/bin/env`, which becomes
  the program and adds nothing to its screen or environment.
- An executable whose name begins with `-` or contains `=`, which `env` would
  misread, starts through a fixed `/bin/sh` script. Messages that shell prints
  (such as bash's warning about a missing locale) reach the screen, and an
  environment name that is not a shell identifier can be dropped.
- Where `/usr/bin/env` or `/bin/sh` is absent, the `env` or `sh` on the `PATH`
  of the `Server`'s environment serves; `ServerOptions.ProcessEnvironment`
  replaces that.
- Resolving a name with a leading dash may pass a resolved path as `argv[0]`.
  Custom `argv[0]` is not supported.
- Below tmux 3.8, both methods return `VersionTooLowError` naming
  `program-owned` before creating a window or running any hook.
- Setup uses the existing placeholder command and inherited window geometry.
  Geometry changes after launch do not alter what the application saw at
  startup.

### Ownership, cleanup, and hooks

- The owner holds one control client until `Wait` finishes or ownership is
  lost. Like other control clients, it requires a filesystem that can hard-link
  the tmux socket.
- Input and termination open a second witness before consuming the first. The
  reply must confirm that consumption and the second witness must still be
  pending. If dispatch leaves continuity uncertain, later operations return
  `ErrProgramReplaced`.
- A connection-bound owner uses exclusive clients rather than shared lanes, so
  waiting does not occupy the lane needed for input or `Kill`. Closing the
  connection ends observation; it does not prove application exit.
- On a subprocess `Server`, a hook that fails after `new-window`, `set-option`,
  or `set-hook` fails the start and names the command it ran after. On a
  `Connection`, a hook that prints or fails through `run-shell` closes the
  connection, and the program's window can stay behind.
- A run sets its own `pane-died` hook on its pane, as `Start` does, so a user's
  global one does not run for that pane.
- A canceled `Wait` leaves the owner available for another wait. `RunProgram`
  attempts bounded pane cleanup after a failed startup or an interrupted wait
  before completion, regardless of `Keep`. Once completion starts, `Keep`
  retains the pane even if capture fails.
- Completion releases observation even if capture or pane removal fails. A
  removal error names the pane alongside the primary error. Cleanup removes
  only the owned pane, preserving panes others added to its window; the window
  disappears when its last pane is removed.
- `Running.SendKeys`, `SendKeySequence`, `Enter`, and `Writer` enforce
  generation admission. Client key-table routing is rejected. Each writer chunk
  and `Enter` has its own admission; a whole write is not atomic.
- `Running.Pane` returns the raw object for observation, resizing, and
  unmanaged operations; its input methods bypass generation admission.
- `Wait` ends with the program, not with what the program started. While
  something else holds the terminal and output is left to read, tmux 3.7 and
  later record the status without signaling it. A check finds it at most 5
  seconds later, so `Wait` can return about 6 seconds after the end. An end in
  about the last half second before the context's deadline (or earlier on a
  busy server) can still be reported as the deadline; a later `Wait` returns
  it.
- While a `pipe-pane` command has yet to read all output, `Wait` leaves the
  pane to it until shortly before the deadline or, without one, for 30 seconds.
  Output unread by then is lost when the pane is removed. A child that keeps
  writing can keep `Wait` waiting that long.

### Failure and recovery

| Condition | Result or error | What remains |
| --- | --- | --- |
| Empty executable or NUL byte | `ErrInvalidServerCommandRequest` | Nothing created |
| tmux older than 3.8 | `VersionTooLowError` (`program-owned`) | Nothing created; no hook runs |
| Retired ID `program-lifetime` | `ServerCommandRequestError` naming `program-owned` | Nothing probed or created |
| Missing executable | Status `1` (2+ operands) or `127` (0 arguments); no exec-error channel | Pane removed unless `Keep` |
| File refused by exec | Script status under glibc `execvp` (via `env` or tmux); status `1` for 2+ operands under musl | Pane removed unless `Keep` |
| Respawn, move, or lost witness | `ErrProgramReplaced` | Replacement pane preserved; witness authority gone |
| Uncertain launch | Error plus partial `Running` naming intended pane when known | Inspect `Running.Pane` (use `WindowName` to find by name); unknown dispatch is not retried |
| Canceled `Wait` | `ctx.Err()` | Program and witness stay live for another `Wait` |
| Canceled `RunProgram` before completion | `ctx.Err()` plus any removal error | Bounded pane cleanup runs regardless of `Keep` |
| Dropped handle or crashed controller | No automatic cleanup | Keep handle reachable; call `Kill` then `Wait` |
| Capture directory cleanup error | `os.PathError` with path | Remove the reported mode-0700 directory manually |
| Child holds terminal after exit | Status returned about 6 s later (or deadline in last ~0.5 s) | `Lines` includes output read ~0.5 s after the check |
| Slow user `pipe-pane` | Status returned after drain, near deadline, or after 30 s | Unread pipe output is lost on pane removal |
| Stalled control client (`Start`/`Run` only) | Status returned; `Lines` may end early | Pane removed unless `Keep` |

### Output and Unicode fidelity

Stdout and stderr share one terminal. `RunResult.Lines` is tmux's final
rendered screen with bounded history, not a byte transcript. Final capture
stages through a private buffer and an owned mode-0700 directory removed after
success or failure, so hook output cannot enter `Lines` and a late daemon write
cannot recreate the removed parent directory with looser permissions.

| Case | `RunResult.Lines` (and argv where noted) |
| --- | --- |
| Color and SGR attributes | Dropped |
| Carriage return (`\r`) | Overwrites the current line |
| Wrapped lines and trailing spaces | Wraps joined; trailing spaces trimmed |
| Wide characters (for example `雪`) | Preserved |
| Combining marks (for example `e\u0301`) | Preserved |
| Tabs (`\t`) | Literal `\t` from tmux 3.6; expanded to spaces before 3.6 |
| Invalid UTF-8 in output | `U+FFFD` from tmux 3.6; dropped before 3.6 |
| Invalid UTF-8 in `StartProgram` argv | Passed as raw bytes (3.8+) |
| Output past `history-limit` | Earlier lines dropped and unrecoverable |
| Output written right before exit | May be missing while `Status` and `Signal` stay exact; wait before exit or write to a file |
| Process closes terminal before exit | Can be ended by `SIGHUP` if tmux closes the other side first |
| Live streaming | `Pane.OpenObservation` (open before triggering output) or `Running.StreamTo` (retains late-subscription/exit gap and connection restriction) |

### Security bounds

- `Kill` dispatches `SIGKILL` to the process group ID tmux expands in the
  protected queue; the signal job runs asynchronously.
- Pane cleanup closes its terminal and does not prove that HUP-ignoring
  descendants have exited. Use `StartProgram`, `Kill`, and `Wait` to observe
  the main process's exit. Shutting down a disposable tmux server closes PTYs
  with the same caveat.
- Outside the guarantee: kernel PID reuse during placeholder replacement,
  process-group reuse before signal delivery, descendants that leave the group,
  and deliberate witness or receipt forgery by another tmux controller.
- Native queue serialization protects ordinary command interleaving; terminal
  ownership does not confine filesystem, network, or privilege access.
