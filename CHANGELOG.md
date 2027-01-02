# Changelog

Notable changes to `github.com/libtmux/libtmux-go`.

Releases are numbered `0.Y.Z` before `1.0.0`. The API is not settled: any
release may change or remove exported identifiers, and the changelog marks
each break. Pin an exact version to avoid one.

Modules are tagged per directory, so each carries its own version: the core as
`vX.Y.Z`, the consumers as `mcp/vX.Y.Z` and `workspace/vX.Y.Z`.

The other published modules keep their own changelogs:
[`workspace`][workspace-changelog] and [`mcp`][mcp-changelog]. Changes that
span modules, such as documentation, CI and release tooling, are listed here.

[workspace-changelog]: https://github.com/libtmux/libtmux-go/blob/master/workspace/CHANGELOG.md
[mcp-changelog]: https://github.com/libtmux/libtmux-go/blob/master/mcp/CHANGELOG.md

## Unreleased

### tmux

- `Running.Kill` no longer signals another pane's process once its own pane is
  gone and a client is attached. A `Session.Start` handle returns nil and a
  `Session.StartProgram` handle returns `ErrProgramReplaced`, as documented;
  before, tmux resolved the missing pane to the client's active one. (#354)
- `Running.Kill` on a `Session.Start` handle now signals nothing and returns
  nil after a respawn gave its pane another process. It signalled that process
  before. (#354)
- `Session.StartProgram` no longer removes the session's active pane when its
  context ends as the program starts. It removes the pane it created, waiting
  up to two seconds for tmux to report it, and the `Running` returned with the
  error names that pane. (#355)
- `Running.Kill` now ends a process that closed its terminal on tmux 3.8. It
  returned nil and signalled nothing before.
  ([libtmux/central#40](https://github.com/libtmux/central/issues/40))
- `Running.Kill` on a command that has ended no longer signals the process that
  got its process ID since, unless that one is another child of the tmux
  server, such as a process of any pane, a popup or a `pipe-pane` command. It
  did with releases before tmux 3.8.
- `Running.Wait` now returns `ErrProgramReplaced` and leaves the window if
  another client emptied the pane of a `Session.Start` command with
  `respawn-pane -E` on tmux 3.8a or later. It waited until its context ended,
  or returned a result without a status or a signal. It can notice up to 30
  seconds late.
- `Session.StartProgram` and `Session.Start` no longer remove a pane they did
  not make. If tmux refused the new window and a user's `command-error` hook
  printed the library's own line for another pane, the cleanup of a failed
  `StartProgram` removed that pane, and its `Running` named it. `Start` did the
  same to the pane's window if its context ended while the hook ran. Both now
  have tmux check the pane's command for a random name that only this start
  gave it.
- A start no longer fails, and leaves a window running `cat`, because an
  `after-new-window` hook printed the library's line for another pane.
- `Running.Wait` and `Session.Run` now return `ErrProgramReplaced` and leave the
  pane if another client respawned the pane of a `Session.Start` or
  `Session.Run` command before `waitForExit` noticed exit, or after it ended
  and before the result was read, including a replacement that exits in the
  same second. Once reported, `ErrProgramReplaced` persists on the `Running`
  handle across later `Wait`, `Kill` and removal calls.
- `Session.Start` now guards every setup command (`remain-on-exit-format`,
  compatibility `pipe-pane`, `pane-died`, and launch `respawn-pane`) on the
  placeholder's random command name, requires `|END` on placeholder receipts,
  and checks the launched `pane_start_command` and PID from `processReceipt`
  before recording `Running.Pane`.
- `Running.Wait`, `Session.Start` and `Session.Run` no longer impose a 10s
  `finishLimit` or 2s cleanup timeout (including placeholder cleanup) on
  tmux before 3.8, preventing client-kill crashes during slow printing
  `after-*` hooks, and now remove only the run's own pane via `kill-pane`
  (preserving user panes joined into its window). Managed programs
  (`StartProgram` / `RunProgram`, tmux 3.8+) keep their 10s completion and 2s
  cleanup bounds so a hung capture still releases its witness client.
- `Running.Wait` now returns a recorded exit status or signal even while a
  nonstop-writing background child keeps `pane_dead=0`, waiting only for a
  user's `pipe-pane` (`pane_pipe=1` and `pane_dead=0`, up to 30 seconds without
  a deadline or a dynamic margin before the caller's deadline).
- `Running.Kill` now returns an error if tmux reported no process ID when the
  command started. It returned nil before, or `ErrProgramReplaced` if a
  `Session.StartProgram` pane was no longer the program's.
  ([libtmux/central#40](https://github.com/libtmux/central/issues/40))

### Documentation

- Fix the release numbering in the package READMEs and release guide to cover
  all `0.x.y` versions. The workspace module uses `workspace/vX.Y.Z` tags.

## v0.2.0, workspace/v0.2.0, mcp/v0.2.0 (2026-12-16)

### tmux

- `NewTempServer`, `WithTempServer`, and `TempServer` manage isolated temporary
  socket directories and cleanup outside tests without touching the caller's
  tmux server. (#175)
- `Pane.Type` and `Pane.SendLine` send literal UTF-8 text without `SendKeysRequest`
  pointer ceremony. `Type` omits Enter; `SendLine` follows the text with a
  separate Enter command.
- `FormatFilter` replaces `TmuxFilter`. Callers referencing `tmux.TmuxFilter`
  must rename it to `tmux.FormatFilter`.
- `Server.EditOptions`, `Session.EditOptions`, `GlobalSessionScope.EditOptions`,
  `Window.EditOptions`, `GlobalWindowScope.EditOptions`, and `Pane.EditOptions`
  return scoped option editors (`ServerOptionEditor`, `SessionOptionEditor`,
  `WindowOptionEditor`, `PaneOptionEditor`) carrying the generated typed `Set*`
  option setters removed from the primary receivers.
- `FormatValues` (`Formats()`) retains all 195 typed format accessors
  while `Session`, `Window`, `Pane`, and `Client` expose 38 everyday direct
  format accessors, reducing exported methods across the four primary models
  from 623 to 300. (#307)
- `Ptr` is removed in favor of Go 1.26's built-in `new(expr)`. Callers
  passing `tmux.Ptr(value)` must replace it with `new(value)`.

### Documentation

- Trim the root [README](README.md) to lead with a quick start and summary
  costs table, add the read-cost and relationship completeness guide at
  [reads-and-relations.md](tmux/docs/reads-and-relations.md), and fix stale
  `ShowEnvironment` and empty-filter documentation. (#316)
- Refresh [BENCHMARKS.md](BENCHMARKS.md) against `go1.26.5` across tmux 3.4
  and 3.8, `tmuxq`, `mcp`, streaming, waiting, and `workspace` parsing. (#319)

### Examples

- The `quickstart`, `option-hook-editing`, `snapshot-browser`, and
  `planned-build` examples now use `WithTempServer`, and
  `control-mode-subscribe` now uses a per-invocation temporary socket directory,
  removing fixed socket names and hand-rolled quickstart socket cleanup. (#175)
- Use a POSIX `sh` `while read` loop for the `StartProgram` EOF input block
  in `examples/run-to-completion` so Linux tmux 3.8 runs without `libutempter`
  avoid the GNU `cat` `SIGHUP` close race after `C-d`. (#320)

### Development

- Enforce Go 1.26 `errors.AsType` across all six workspace modules in
  `TestNonTestCodeUsesErrorsAsType`, replace remaining legacy `errors.As` calls,
  and modernize loops and `WaitGroup.Go` usage. (#315, #319)
- Unwrap `mise` and `asdf` shims when resolving the tmux binary in test
  harnesses, stabilize `Pipe` leading-dash tests, and harden `StartProgram` EOF
  fixtures on tmux 3.8. (#317)

## v0.1.4, workspace/v0.1.4, mcp/v0.1.4 (2026-12-15)

### tmux

- `Session.RunProgram` and `Session.StartProgram` accept an executable and
  literal arguments, including a singleton executable and empty arguments.
  They require tmux 3.8.
  Cancellation attempts pane/PTY cleanup; a hangup-ignoring application may
  survive. (#176)
- `Server.Capability` and `Server.Capabilities` report feature availability
  against the connected daemon. The queries start no server and distinguish
  the literal-argument primitive's tmux 3.3a floor from owned lifetime on 3.8. (#176)
- `Running.SendKeys`, `SendKeySequence`, `Enter` and `Writer` deliver input.
  Owners from `StartProgram` refuse stale input and destruction with
  `ErrProgramReplaced`. A dispatch that cannot confirm continued ownership
  retires the handle. Startup and cleanup preserve panes added by others.
  Partial results identify the intended pane after an uncertain launch. (#176)
- `Running.Wait` captures managed screens through a private buffer and file,
  excluding capture-hook messages. Cleanup removes the owned temporary
  directory after success or failure and reports removal errors.
  Completion releases observation even when capture or pane removal fails.
  `Keep` retains the completed pane. (#176)
- `RunResult.Lines` preserves final rows containing printed Unicode spaces
  when it trims terminal padding. (#238)
- A foreground `Server.RunShell` on a connection with `AsTmuxCommand` set
  reports `ErrCommand` for parser diagnostics in tmux `next-3.9`'s parent
  reply. Output in child command replies stays available. (#240)
- `SelectLayoutRequest.ValidateForPanes` checks layout syntax and classic pane
  capacity without starting tmux. (#241)
- `Session.Run` and `Session.Start` attempt to remove their window if startup
  fails after tmux returns its ID, including cancellation with `Keep` set. (#250)
- `Session.Run`, `Session.Start`, and `Running.Wait` report a failed window
  removal with the window ID. `Session.Run` retries a failed removal after
  command completion. A successful retry preserves the command result or
  any primary error. (#250)
- Typed accessors cover tmux 3.8 options including `theme`, the theme colours
  and `pane-scrollbars-timeout`. On 3.8, use window scope for
  `display-panes-active-colour`, `display-panes-colour` and
  `display-panes-time`. Earlier releases use session scope for these three
  settings. (#253)
- Typed hook values cover tmux 3.8 client, session, window and pane events.
  The `after-queue` accessor is available on older daemons. (#253)
- `FormatDecodeError.Offset` counts bytes from the start of the named encoded
  field. A field boundary or record-ending error reports the field's byte
  length. (#255)
- `Server.SessionByName` accepts periods and colons in stored session names,
  including names produced by tmux format expansion. (#257)
- `NewSessionRequest`, `NewWindowRequest`, `SplitPaneRequest` and
  `NewPaneRequest` document tmux's format expansion in creation names and
  directories. The window example shows which directory tmux uses when both
  the literal and expanded paths exist. (#257)
- `Server.Snapshot` and record lookups preserve tabs and newlines quoted by
  tmux 3.8, including in multiline pane start commands. (#262)
- `FormatDecodeError` identifies a listing row cut short by tmux even when a
  complete row follows it. If `Session.NewWindow` returned a window ID with
  this error, use `Window.Refresh` to read the created window. (#262)
- `Server.PinDaemon` gives a caller a private Unix socket alias for one
  live daemon. Use the alias for the work that must stay on that daemon,
  then call the release function to remove the alias. (#8)

- `Pane.LastOutputTime` reports the last time a pane wrote output on tmux
  3.8 and later. A pane with no recorded output time returns false. (#38)
- `Server.Kill` returns once nothing accepts a connection at the socket. tmux
  answers `kill-server` before the daemon exits and drops every connection it
  accepts until then, so a command sent straight after `Kill` could read
  `server exited unexpectedly` instead of starting a replacement daemon. `Kill`
  reports a daemon still accepting connections after ten seconds.
- `Connection` no longer attaches `ErrOutcomeUnknown` to unsent calls rejected
  after the lane pool drains; those calls report `ErrControlClosed` alongside the
  underlying stream failure. (#303)
- `Session.Windows`, `Session.Panes`, `Window.Panes`, and `Window.LinkedSessions`
  now return `false` when produced by a narrower query or `$TMUX_PANE`
  discovery that did not materialize the complete relation. (#304)
- `ControlClient.NextNotification` now classifies terminal protocol and fatal
  stream read errors with `ErrControlStreamLost` and `ErrControlClosed`
  alongside their underlying cause. (#305)
- `Running.StreamTo` now gates its destination writer on teardown so a canceled
  stream stops issuing writes and waits for an active non-stalled write before
  returning.
- `Session.WithoutSnapshot`, `Window.WithoutSnapshot`, `Pane.WithoutSnapshot`,
  and `Client.WithoutSnapshot` return zero-I/O copies detached from their parent
  snapshot so sibling snapshot records can be garbage collected.
- `Server.PinDaemon` now classifies unsupported socket pinning under
  `ErrSocketPinUnsupported` and falls back on Linux to an `O_PATH` `/proc` file
  descriptor when hard-linking is unavailable or exceeds the Unix socket path
  limit.
- `Session.StartProgram` now falls back to `sh` resolved from `PATH` when
  `/bin/sh` is unavailable.
- `Session.ResolveActiveWindow`, `Window.ResolveSession`, `Pane.ResolveWindow`,
  and `Pane.ResolveSession` now run targeted window or pane listings instead of
  a whole-server snapshot, cutting each resolution from six commands to three
  (or one on a daemon-bound handle). `Server.Sessions`, `Server.Windows`,
  `Server.Panes`, and `Server.Clients` document their six-command snapshot cost.
  (#306)

### tmuxq

- `Where`, `First`, `ExactlyOne`, `WhereSeq`, `FirstSeq`, and `ExactlyOneSeq`
  now reuse and clear one scratch candidate across iterations, reducing
  1,000-record `Where` and `Matching` passes from 1,001 heap allocations to 2
  and zero-match `First` passes to 1; predicates must not retain the `*T`
  pointer across calls or after a query returns. (#306)

### tmux/tmuxtest

- `tmuxtest` now falls back to `sh` resolved from `PATH` when `/bin/sh` is
  unavailable under `FixedShell`.
- `TypeAndWait` handles commands ending in a semicolon or shell comment. It
  waits for the completion marker after control returns to the shell. (#243)
- `WaitForScreen` reports the last known pane screen after a canceled wait. If
  the initial capture never completed, it attempts one bounded diagnostic read
  and reports whether the screen is unavailable. (#246)
- `tmuxtest` prints a package-qualified command to rerun a failed test when Go
  embeds the package path. A failed suite also reports the selected tmux
  version when it can read it. (#249)
- `NewServer`, `NewServerWithOptions`, and `Main` now select the `tmux`
  executable from `LIBTMUX_TEST_TMUX` before falling back to `LIBTMUX_TMUX` and
  `PATH`. An empty or whitespace-only value counts as unset, and
  `ServerOptions.Binary` still overrides the environment. (#190)
- Harness cleanup retries an explicit `kill-server` failure after waiting up
  to three seconds for the daemon to exit. (#38)

### Development

- Update `x/term` to v0.48.0 for the workspace CLI and `x/sys` to v0.50.0
  for workspace and MCP. (#198)
- Enforce the contributor guide's 80-column example limit in CI. The shared
  checker covers published Go examples, code in Go doc comments, and Markdown
  code blocks. Private test helpers use gofumpt. (#39)
- `mcp-swap` checks each byte of an incomplete preflight reply once, so a
  large partial reply reaches the output-size diagnostic without spending its
  timeout rescanning stdout. (#239)
- The contributor guide explains why each complete reference example needs
  its own test file. The reference site copies the whole file. (#250)
- The contributor guide uses the same version-aware test runner as CI. It runs
  the theme example on tmux 3.8 and omits it on older releases. (#253)
- The retained pane exit-status test covers Ubuntu 24.04 arm64's
  `libutempter`-linked tmux package `3.4-1ubuntu0.2`. `tmux/docs/contracts.md`
  gives the reproduction command and a tmux 3.8 control. (#260)
- `LIBTMUX_TMUXP_EXAMPLES` selects the examples directory for the optional
  workspace corpus test. An explicitly selected directory must contain
  `.yaml` examples. The test rejects parse failures outside the pinned
  exceptions. (#261)
- Root-tag CI checks Go module pins against the newest release tags reachable
  from the checked-out commit, excluding the root tag under test. Other
  builds use the newest visible release tags. (#265)
- Standalone example tests keep their socket directories until the suite
  checks for tmux servers that survived cleanup. (#234)
- The `mcp-swap` transaction-lock link-count check passes pinned lint on Linux
  arm64 and amd64. (#258)
- The contributor guide describes how to publish and verify one stable Go
  release note for the three module tags. It includes a v0.1.3 draft. (#235)
- The stress workflow repeats the real-tmux suites on macOS and Ubuntu and
  reports failure rates, the slowest tests, and sampled peak counts of
  controlling terminals and live tmux processes. It keeps completed modules’
  reports if a run is interrupted and fails the job after all repetitions
  finish if it recorded a failure. The
  [macOS CI guide](.github/MACOS_CI.md) describes the test constraints. (#38)
- CI checks that the support scripts handle captured subprocess output as
  bytes or text according to the selected mode. (#201)
- The support scripts require ruff 0.17.8 or newer.
- `scripts/test-module.sh`, `scripts/matrix.sh` and `scripts/ci-plan.sh` are
  now typed Python with tests, run with uv as
  `scripts/test-module/run_tests.py`, `scripts/matrix/matrix.py` and
  `scripts/ci-plan/ci_plan.py`. The `testing-the-mcp-server` skill's driver
  moved from `references/drive.py` to `scripts/drive-mcp/drive_mcp.py`. A
  `scripts` CI job formats, lints, type-checks and tests every script. A script
  that runs a command stops it, with everything it started, when it runs past its
  limit. `drive_mcp.py --strict` exits 1 when a tool declares an `outputSchema`
  and answers without structured content.
- `PARITY.md`, `mcp/PARITY.md`, the Python parity manifest and its tests, the
  `libtmux:parity` markers, the tmuxp-generated expected outputs under
  `workspace/testdata/tmuxp`, and the script that compared this MCP server with
  the Python one are gone. The tmuxp example workspaces stay as test inputs.
- CI builds tmux and runs `apt-get` through the shared build-tmux and apt-get
  actions of `libtmux/.github`, pinned by commit. The repository no longer
  carries its own `tmux_build.py`, `tmux-releases.toml` or `scripts/apt-get.sh`;
  a new tmux release's checksum goes to `libtmux/.github`.
- The release matrix and rejected-version CI jobs use the pinned
  `libtmux/setup-tmux` action to install tmux. (#233)
- The contributor guide shows how to install tmux 3.3a and 3.8 with
  `mise-tmux` and run both versions in the required local matrix. (#233)

### Documentation

- The README links the per-feature tmux requirements and the JSON capability
  manifest, including which operations require a newer server. (#237)
- The example guide explains which sessions the named-socket programs
  remove when they finish. (#234)
- `LIBTMUX_ARENA_DESCRIPTOR` identifies a daemon lent to the documentation
  examples. The tests verify its PID, socket and challenge before running
  and remove only their own sessions. Examples that change daemon-wide
  settings use private servers. (#8)
- `fast-path` and `quickstart` report their temporary socket paths and keep
  their socket directories if tmux refuses to shut down. (#8)
- `BENCHMARKS.md` refreshes the tmux 3.4 execution-path measurement, adds a
  local `tmuxq` allocation table, corrects the direct-path process count note
  from 32 to 17, and labels pre-version-gate tables as historical. (#275, #306)

### workspace

- `workspace.Parse` rejects null window entries and preserves the positions of
  null entries in a pane list. Native `tmux-workspace load` accepts a null
  `panes` field as one implicit pane. (#241)
- `tmux-workspace load` checks the pane forms accepted by the delegated Python
  builder. Use omitted `panes` or `panes: [null]` for a blank pane in the
  default builder. (#241)
- `tmux-workspace validate` applies the loader's structural checks to the
  document as written, offline. The CLI guide shows its single NDJSON
  result. (#241)

### Examples

- `pane-io` uses a private socket and reports its path if tmux refuses
  shutdown. (#266)
- `window-rename` reads back the renamed window and verifies its ID. (#286)
- `window-move` verifies the destination session and index after moving a
  window. (#286)
- `layout` and `environment` start private servers and report their socket
  paths if shutdown fails. `layout` reads back both pane widths, and
  `environment` prints the window it creates. (#286)
- A `Session.NewWindow` example uses the returned window ID and
  `Window.Refresh` to recover after cancellation during creation. (#250)
- Two copies of the `run-to-completion` example can run side by side. Each
  starts and stops its own tmux server. (#234)
- `queries`, `object-model`, `filter-query`, and `byte-streams` use private
  sockets for each run. If shutdown fails, the program reports the socket
  path and keeps its directory. (#234)
- The public `tmux` Go examples start local daemons on private sockets.
  If shutdown fails, the example reports its socket path for recovery. (#8)
- The complete Go API examples run as standalone files with
  `go test -count=1 -v example_test.go`. (#38)
- The `mcp` and `workspace` examples on pkg.go.dev compile in a separate
  module. (#38)

## v0.1.3, workspace/v0.1.3, mcp/v0.1.3 (2026-11-07)

### tmux

- `Pane.CaptureToFile` no longer leaves its scratch buffer, which holds the
  pane's screen, on the server when the caller's context is cancelled or its
  deadline passes. Capture, save, and delete reach tmux as one command list; a
  list that fails part-way is cleaned up on a 2-second context the caller
  cannot cancel, and a cleanup failure is joined into the returned error.
  (#133)
- `Session.Run` on a `Connection` no longer leaves that buffer when its finish
  limit expires while it reads the final screen. (#133)
- `Pane.CaptureToFile` and `Server.SaveBuffer` create a new file with mode
  0600 instead of the umask's mode, commonly 0644, which left a pane's screen
  readable by every local user. A file that already exists keeps its mode, and
  a failed call removes the file it created. (#140)
- `Plan.SendKeys` and `Plan.ClearHistory` now refuse an unsupported flag under
  `FailUnsupported` and report it under `DegradeUnsupported`, as
  `Pane.SendKeys` and `Pane.ClearHistory` do. A plan on tmux 3.3a with
  `KeyName` or `ResetHyperlinks` used to drop the flag and succeed. (#131)
- `Plan.Run` applies the unsupported-feature policy, and every other check this
  package can make, to all steps before it sends the first. A step that targets
  an object an earlier step creates is checked against a placeholder, so a plan
  no longer refuses after it has already changed tmux. `Plan.Preview` checks
  those steps too and leaves out only their arguments. (#131)
- A plan refuses a `Ref` returned by another plan's step with a `PlanError`
  before sending anything. Refs from `Session.Ref`, `Window.Ref`, `Pane.Ref`
  and the ID constructors still work in any plan, and a plan copied by value
  keeps recognizing its own step refs. (#131)
- `Window.Ref` carries the window's exact winlink as of the call, which
  `Plan.UnlinkWindow`, `Plan.LinkWindow`, `Plan.MoveWindow` and
  `Plan.SwapWindow` use to address one linked view. A later renumbering is not
  followed. (#131)
- The window operations whose `Window` methods name the winlink, such as
  `Plan.RenameWindow`, `Plan.SelectWindow` and `Plan.KillOtherWindows`, use it
  too. `Plan.KillWindow` keeps the window ID, as `Window.Kill` does, and so do
  `Plan.SetOption` and `Plan.SetHook`, as `Window.SetOption` and
  `Window.SetHook` do without format expansion. (#131)
- `Pane.Ref` carries the pane's exact target, which the pane operations use as
  the `Pane` methods do, so a pane in a window linked more than once is the one
  meant. (#131)
- A `Window.Ref` or `Pane.Ref` whose record cannot name its placement makes the
  operations that need it refuse with a `PlanError`, instead of falling back to
  the bare ID. (#131)
- `ServerRef` addresses the server explicitly. `Plan.SetEnvironment` and
  `Plan.UnsetEnvironment` with `ServerRef` or the zero `Ref` render
  `set-environment -g` and `-g -u` instead of failing with `operation has no
  target`. (#131)
- `Pane.SendKeys`, `Pane.Enter` and the capture methods document that a nonzero
  exit with empty stderr is success, matching their behavior and the package's
  rule for mutations. The attach family is the documented exception. (#131)
- `Pane.WaitForText` returns a `*PaneEndedError` with `ServerGone`, which
  matches `ErrNoServer`, when the server is killed while it polls. Before, a
  poll that met the kill could come back with exit 0 and no error line, or
  only `no current target`, and the wait returned an unclassified error. A
  reply it cannot read now makes the wait ask the server whether it is
  running. (#156)

### Documentation

- The READMEs say the core module has no third-party Go dependencies and needs
  tmux at runtime.
- `Server.SearchSessions` is described as tmux filtering the listing, plus the
  identity probes that detect a replaced daemon.
- The concurrency contract in `DESIGN.md` and the package documentation now
  agrees: a `Server` and its derived values are safe for concurrent method
  calls. (#131)
- The README shows `Session.Refresh` asking tmux again and returning a
  replacement, leaving the record it was called on unchanged; `Window.Refresh`
  and `Pane.Refresh` work the same way. (#130)

### Development

- CI rebuilds incompatible cached tmux installations before running tests.
  Release downloads use checksum pins in `.github/tmux-releases.toml`. (#135)
- A failing test no longer prints the environment of the process that ran it.
  Test servers over a fake runner carry a fixed environment, and a recorded
  request prints its variable names but not their values. (#139)

## v0.1.2, workspace/v0.1.2, mcp/v0.1.2 (2026-11-01)

No entries for `tmux`.

### Documentation

- The quickstart owns a unique temporary socket path and cleans it up. Other
  fixed-name examples state that their socket name must be unused.
- Control-based examples state their tmux 3.7 requirement. Version-refusal
  guidance distinguishes a withheld operation from its read-only probe, and
  MCP startup guidance describes the tmux sessions that outlive a client.
- Snapshot examples describe sequential collection rather than an atomic
  single-command read. Queries over the captured records still run locally.

### internal/tools

- `mcp-swap use` and `revert` no longer stop with `configuration changed since
  mcp-swap wrote its newest layer` or `configuration changed before revert`
  after a client rewrites its own configuration, as Claude Code and Grok do.
  They refuse when the `tmux` entry they wrote differs. (#111)
- `mcp-swap use --scope project` from a second checkout now stops once the file
  has changed since the last swap, naming the first checkout and the
  `revert --scope project` to run first. (#111)
- `mcp-swap revert` of a file a client has rewritten puts back only the `tmux`
  entry, or removes it when the file had none, and keeps the client's changes
  and the file's mode. A file still as the swapper left it is restored whole.
  (#111)
- `mcp-swap use` now refuses to copy an empty `LIBTMUX_TOOLSETS` out of an
  entry it did not write, which the Go server reads as no toolsets. The error
  names `--env LIBTMUX_TOOLSETS=inspect,manage,execute` for the default
  toolsets and `--env LIBTMUX_TOOLSETS=` to keep the empty value. (#112)

## v0.1.1, workspace/v0.1.1, mcp/v0.1.1

### tmux

- `Window.SelectLayout` and `Server.ValidateLayouts` accept a JSON layout from
  tmux 3.8, the first release that reads one. An older daemon is refused with
  `ErrVersionTooLow` before `select-layout` is sent; upgrade to tmux 3.8 to
  apply a JSON layout. (#96)

  On tmux 3.8, the pane format fields it added, such as `history_added` and
  `pane_modal_flag`, are requested and read. On an older daemon they are not
  requested, so their `FormatValues` accessors report no value.
  `Pane.DisplayPopup` on tmux 3.8 returns an error when `TargetClient` names a
  control-mode client, which tmux 3.8 would otherwise silently ignore; an
  older daemon is sent the request unchanged.

- `tmux.NewServer` now uses the socket in `LIBTMUX_SOCKET_PATH`, else the name
  in `LIBTMUX_SOCKET`, when `ServerOptions` names no socket. A process that sets
  either variable now reaches that socket, with `LIBTMUX_SOCKET_PATH` winning
  when both are set. A variable that is empty or only whitespace counts as
  unset, each one alone. With neither set, tmux still gets no `-L` or `-S` and
  picks the server itself, so a program that sets neither behaves as before.
  `ServerOptions.ProcessEnvironment` supplies the variables when it is set.
- Add `SocketSelection.Source`, which reports what chose the socket as
  `tmux.SocketSourceExplicit`, `tmux.SocketSourceEnvironmentPath`,
  `tmux.SocketSourceEnvironmentName`, or `tmux.SocketSourceTmux`.

### tmux/tmuxtest

- `tmuxtest.NewServerWithOptions` and `tmuxtest.NewControlMode` now remove
  every `LIBTMUX_SOCKET*` variable, as well as `TMUX` and `TMUX_PANE`, from the
  environment of the tmux they start, and no longer remove `TMUX_TMPDIR`.
  A child that runs tmux without a socket therefore looks in the directory
  the process was given.
- `tmuxtest.Main` now fails the run when a test leaves a tmux server running,
  even if every test passed. It scans the whole suite directory for sockets,
  stops each server answering on one with `kill-server`, and reports how many
  it found without naming a path. Before, only servers registered with the
  harness were stopped, and a server started by a bare `tmux` outlived the
  run with its directory deleted. `Main` keeps the directory while a server
  still answers in it.
- `tmuxtest.Main` exits 2 without running a test when the suite directory is
  not private to the user.
- `tmuxtest.Main` clears `TMUX`, `TMUX_PANE` and every `LIBTMUX_SOCKET*`
  variable from the test process for the length of the suite. Before, only
  `TMUX_TMPDIR` was redirected, so a suite started from inside tmux sent a
  command that named no socket to the server around it, because tmux follows
  `TMUX` over `TMUX_TMPDIR`. `Main` now exits 2 without running a test when any
  of them is still set, or when the default socket would land outside the
  suite's directory.

## v0.1.0, workspace/v0.1.0, mcp/v0.1.0

### Documentation

- Releases are numbered `0.1.N` from the first final release, `0.1.0`, and no
  release carries an `-alpha` or other prerelease tag unless the maintainer asks
  for one. Each release increments `N`, and any release may still change or
  remove exported identifiers, so pin an exact version. The README, package
  READMEs, `tmux` package documentation, `SECURITY.md` and `DESIGN.md` say so.

## v0.0.1-alpha.13, workspace/v0.0.1-alpha.13, mcp/v0.0.1-alpha.16

### Documentation

- Package READMEs no longer say CI runs on macOS. The root README support table
  lists the clipboard query, floating panes, and JSON layouts, and the pane
  wait example says it needs tmux 3.7.
- The README names the commands that escape the guard when nested inside
  another command, with the failure each causes, and `wait_for_text` states
  that its polling path can miss rows. (#82)
- The README limits the advice to name `break-pane` to nested and key-bound
  text, since a direct raw `break-pane` is refused on tmux 3.7 even with a
  name. `mcp/PARITY.md` no longer counts tools, and the `wait_for_text`
  description no longer claims the polling path misses rows from the pane's
  history. (#83)
- The README says tmux 3.3a ends the server on `refresh-client -l` at once
  when the attached client's terminal has the `Ms` clipboard capability, as
  `xterm-256color` and `tmux-256color` do. Before, it said 3.3a waits for the
  terminal not to answer, which is what 3.4 to 3.6 do. (#85)

### tmux

- Wait: add `Pane.WaitForText`, a pane-text wait that polls `capture-pane` on
  every supported tmux release and returns `PaneEndedError` when the pane or
  server ends first, and the `PaneTextWait` holds the text read so far. (#84)

## v0.0.1-alpha.12, workspace/v0.0.1-alpha.12, mcp/v0.0.1-alpha.15

### Development

- CI no longer runs the module tests on macOS. macOS stays supported on a
  best-effort basis, and CI coverage for it is highly limited. (#74)
- Move the long contract paragraphs of the `mcp`, `workspace`, and `tmux`
  READMEs to `mcp/docs/contracts.md`, `workspace/docs/contracts.md`, and
  `tmux/docs/contracts.md`. Each README keeps short bullets and links its page.
- The `workspace` README quotes `ExampleParse_unknownField`, so the refusal of
  an unknown field is shown by a test that runs.

### tmux

- Owned control clients, connections, notifications, and pane observations
  require tmux 3.7. Acquisition pins the selected socket before starting
  control mode; filesystems unable to retain it refuse acquisition. Cold
  creation can return a detached session if later attachment fails. (#60)
- Named buffer deletion and rename, including `CaptureToFile` abort cleanup,
  require tmux 3.4. Explicit named paste-and-delete remains available on 3.3a.
  Foreground `RunShell` captured client output requires 3.5; pane-targeted,
  background, and `AsTmuxCommand` jobs retain native output semantics. (#60)
- Exact tmux 3.7 refuses a colon or period in window and session names passed
  to `new-window -n`, `new-session -n` or `-s`, `rename-window` and
  `rename-session`, before any effect. (#60)
- Control acquisition names its client `client-<pid>` instead of polling
  `list-clients`, so a user's `after-list-clients` hook no longer fires.
  (#60)
- Raw `break-pane` and unnamed typed `BreakPane` refuse exact tmux 3.7;
  explicitly named typed calls retain the naming repair. Literal
  `split-window -p` refuses defective tmux 3.4; typed percentage requests
  keep their conversion. (#60)
- The same checks apply to literal commands sent through `Connection.Call` and
  `ControlClient.Call`, and resolve aliases and unique prefixes the way tmux
  does, so `breakp` and `new` are checked as the commands they name. (#60)
- Literal `select-layout` on tmux 3.3a refuses an unparseable or empty layout
  and `-o`, which exit the server. (#60)
- Literal `refresh-client -l` refuses tmux below 3.6a: 3.3a exits the server
  when the client has a terminal, and 3.4 through 3.6 exit it when that client
  leaves before its terminal answers. The typed `RefreshClient` request
  withholds the flag below the same release. (#60, #77)
- The optional feature gates read their tmux floors from one capability
  registry, and `capabilities.json` at the repository root is emitted from
  it for the docs capability pages. A test fails when the two differ. (#60)

### tmux/tmuxtest

- Screen helpers use capture polling below tmux 3.7. Explicit control helpers
  retain the control acquisition requirement. (#60)

## v0.0.1-alpha.11, workspace/v0.0.1-alpha.11, mcp/v0.0.1-alpha.14

### Development

- The README link check now also follows absolute links to this repository's
  `master` branch, and holds the root and `tmux` READMEs to a heading that
  links each package's directory.
- The `workspace` tests now hold every `tmux-workspace` command in the
  Markdown to a subcommand and flags that exist, and the `mcp` tests do the
  same for `libtmux-mcp` flags and the `LIBTMUX_` variables a command sets.

### tmux

- Require tmux 3.3a or newer. Every operation refuses an older daemon or
  executable, including unpatched 3.3 and anything before 3.2, with
  `ErrVersionTooLow` before sending anything, and a `Plan` leaves its
  operations skipped. Upgrade tmux and restart its server, or pin the previous
  release. (#59)
- Check the selected daemon, not only the executable, in `Server.RequireVersion`
  and `Server.Cmd`. A cold handle sends one extra read-only probe on its first
  dispatch. `Server.Version` on an unbound handle and `Cmd` with `-V` or `-h`
  still report the executable. (#59)
- Refuse a version that names no release, such as a bare `master`, an OpenBSD
  token or a `-dev` suffix, as unrecognized instead of too low. Releases with
  one patch letter, `-rc` and `-rcN` candidates, and `next-X.Y` builds are
  accepted, and candidates and development builds rank below the release they
  name. (#59)
- Rank `X.Y-rc` and `X.Y-rcN` below `X.Y` in `Version.Compare` and
  `Version.AtLeast`, as `next-X.Y` already ranked, so a feature gate opens on a
  candidate only when it names that candidate. (#59)
- Open the JSON layout, the 3.8 format fields and the control-client popup
  refusal from 3.8-rc2, the earliest build measured, instead of 3.8. (#59)
- Remove `WindowHookValues.WindowLinked` and `WindowUnlinked`, which tmux
  before 3.3 kept as window hooks. This is a breaking change for anything
  calling them; read the hooks from `SessionHookValues`. (#59)
- Return `3.3a` from `ControlNotificationKind.MinimumVersion` for a
  notification every supported tmux emits, where it returned `3.2a` or `3.3`.
  Pass the result to `Server.RequireVersion` unchanged; compare it against
  `MinimumSupportedVersion`, not a literal. (#59)
- Raise `MaximumTestedVersion` to `3.8`, the level a bare `master` build now
  reports. (#59)
- Add `ErrVersionCheckFailed`, which matches any failure of the version check;
  a command that fails with it was never sent. (#59)
- Add `VersionTooLowError.Reason`, the refusal without the advice to upgrade
  or pin. (#59)
- Stop `Session.Run` from handling tmux 3.2's dead-pane notice. Output that
  resembles it is kept. (#59)
- Add `FormatValues.ImageSupport` for tmux's `image_support` variable. (#59)
- Omit `DisplayPopup`'s `NoKeys` on tmux 3.9 and later, where a popup is a
  floating pane and the flag no longer exists. (#59)

## v0.0.1-alpha.10, workspace/v0.0.1-alpha.10, mcp/v0.0.1-alpha.13

### Development

- The install gate also runs `go install` for `tmux-workspace`, the command
  `workspace/CLI.md` documents, against the latest published workspace module.
  (#24)
- The `mcp` tests now pass where the core utilities are one multi-call
  program, as on Ubuntu 26.04. (#53)

### tmux

- `RunResult.Signal` is now an `os.Signal`, nil when no signal ended the
  command, where it was tmux's text: `9` on Linux, `kill` on macOS and the
  BSDs. Compare it with `os.Kill` or a `syscall` constant. (#53)
- `RunResult.Status` is now -1 when the command did not exit on its own, as
  when a signal ended it, where it read 0. Zero now always means success.
  (#53)
- `Session.Run` now joins lines the window's width wrapped. (#53)
- `Pane.Writer` now types a write of any size, so `io.Copy` into a pane works;
  a line over tmux's 16 KiB command limit used to fail with "command too
  long". (#53)
- `Server` methods no longer fail with `exec: WaitDelay expired before I/O
  complete` on a loaded machine. (#53)
- `Server.WaitFor`, `Server.RunShell`, and `Server.IfShell` now return an
  error matching `ErrNoServer` when the tmux server exits under them, where
  they returned success. (#53)
- `Server.RunShell` and `Server.IfShell` on a connection-bound server now
  return what the command printed, where any output broke the connection.
  (#53)
- `Server.WaitFor`, `Server.RunShell`, and `Server.IfShell` on a
  connection-bound server now run on a control client of their own, so a
  canceled or slow call no longer holds a lane. `Connection.Close` ends one
  with `ErrControlClosed`. (#53)
- `Session.Run`, `Session.Start`, and `Running.Wait` now work on a session
  bound to a `Connection`, and `Running.Kill` no longer waits behind a `Wait`
  parked on a single lane. (#53)
- `Connection` no longer returns a lane to its pool before tmux finishes a
  command whose caller stopped waiting, so the next caller no longer waits
  behind it. (#53)
- `PaneObservation` now keeps only its own pane's output, so a busy pane
  beside it no longer fills the observation's queue and ends it. (#53)
- `PaneObservation.WaitFor` no longer copies its retained text on every
  write: one mebibyte in 80-byte writes takes 14 ms instead of 2.5 s, measured
  with `go test -run '^$' -bench PaneObservationWaitForBatches ./tmux/`. (#53)
- Add `NotificationOptions.BacklogBytes` to size a notification stream's
  backlog. Zero keeps the 16 MiB default; less than 64 KiB is refused. (#53)
- Remove `SubscriptionRequest.Session`, which selected nothing: tmux evaluates
  a session-scoped subscription against the stream's own session. Delete it
  from any request that sets it. (#53)
- `ControlClient.NextNotification` and `NotificationStream.Next` now
  serialize concurrent calls, so a queued notification is no longer left
  unread behind a blocked reader. (#53)
- `NotificationStream` reads after the stream ends now match
  `ErrControlClosed`, and also `os.ErrClosed` after `Close` or
  `ErrControlStreamLost` when tmux ended it. (#53)
- `CommandError` now keeps tmux's "command too long" when it redacts the
  command, where it said only that the command exited 1. (#53)

### tmux/tmuxtest

- `tmuxtest` cleanup no longer fails intermittently on Debian and Ubuntu
  builds of tmux, which answer `server exited unexpectedly` for a moment after
  `kill-server`. (#53)

### examples

- Add `layout`, which splits a window and reads back the pane widths. (#53)
- Add `queries`, which runs every filter the `tmuxq` README shows. (#53)
- Add `any-slice`, which runs the `tmuxq` helpers on a slice with no tmux.
  (#53)
- Add `object-model`, which shows that a rename returns a new record and a
  lookup that finds nothing. (#53)
- Add `testing-a-program`, a whole test file that runs a program in a pane.
  (#53)
- `quickstart` is now a whole program that runs a command with `Session.Run`
  and prints its screen and exit status. (#53)
- Every example now starts a tmux server of its own, on a private socket with
  an empty config, so it no longer reaches or reads the tmux you use. (#53)
- Every example's page now shows its program and what it prints. (#53)

## v0.0.1-alpha.9, workspace/v0.0.1-alpha.9, mcp/v0.0.1-alpha.12

### Development

- The tmux matrix, the documented supported range and the benchmark tables
  move from 3.8-rc to 3.8-rc2, which replaced it upstream. (#21)
- The documented-range check reads a numbered release candidate such as
  `3.8-rc2`. (#21)

### tmux

- On tmux 3.8, abandoning a `WaitForModeLock` wait no longer costs the
  channel an unlock: tmux drops the wait of a client that was killed (tmux
  issue 5614), so a second unlock fails. `WaitForModeLock` and `WaitFor`
  say the extra unlock applies before 3.8. (#21)
- Add `SelectLayoutRequest.Validate` to check layout requests without tmux I/O.
  Workspace parsing uses the same validation as core layout operations. (#15)
- Add `Server.ValidateLayouts` to check every layout and required pane count
  before mutation. Version-sensitive names use the selected daemon; only an
  unbound cold endpoint falls back to the configured client version. (#15)
- `Window.SelectLayout` and `Plan.SelectLayout` reject invalid classic layout
  checksums, integer overflow and malformed trees before dispatch. Custom
  layouts support up to 256 nested parents; tmux validates their geometry. (#15)
- `Plan.SelectLayout` accepts unique named-layout abbreviations for the running
  tmux version. Plans check every recorded layout before dispatching any
  operation, including forward references. (#15)
- Remove `Color88`. tmux 3.2a and later reject `-8`, so `ServerOptions.Colors`
  rejects the numeric mode 88 before looking up the executable rather than
  deferring the failure to the first command. Use `Color256` or the default.
  (#15)
- `Server.SwitchClient` now anchors its target with tmux's exact-match `=`
  prefix. An unanchored target resolves by prefix, so a session name that
  matched no session exactly but started a different one's name switched
  to that other session silently instead of failing. (#15)
- `Server.AttachSession` and `Session.Attach` now send the attached tmux
  client `SIGTERM` on Unix cancellation, requesting a graceful disconnect
  before the runner's existing bounded forced cleanup takes over, instead of
  killing it outright; other platforms are unchanged. A daemon that cannot
  respond in time may still leave the caller's terminal to restore. (#15)
- `Version.AtLeast` now ranks a `next-X.Y` development build below the
  release it names instead of treating it as already reached, so a feature
  gated on that version no longer reports present on a snapshot that has
  not shipped it yet. (#15)

## v0.0.1-alpha.8, workspace/v0.0.1-alpha.8, mcp/v0.0.1-alpha.11

### Development

- The tmux matrix runs 3.8-rc alongside the released versions it already
  covered. (#16)
- A CI job reports each module's exported API difference against that
  module's last tag. (#16)
- A check fails when a tracked file is binary. Running a generator directly
  drops a build artifact in the repository root that the generated-file
  freshness gate cannot see, because an untracked file never appears in a
  diff. (#16)
- Every published Markdown code region compiles on its own, in a module of
  its own, so a region cannot depend on a binding an earlier region in the
  same source file created. A `given:` marker on the source comment declares
  what the region assumes and renders as the block's first line. (#16)

### tmux

- Add `Server.SessionByName` to look up a session without listing and
  comparing every session name. (#16)
- `Session.ResolveActivePane` and `Window.ResolveActivePane` report absence
  through `ErrNotFound`. Remove the boolean result from callers. (#16)
- Add `PaneObservation.WaitFor` to wait for matching output without polling
  captures. (#16)
- Window and pane handles remain valid across window renumbering and report
  a missing target after their window is removed. (#16)
- `Running.Wait` gives concurrent callers independent context deadlines
  while preserving the command's recorded outcome. (#16)
- Buffer transfers, `Pane.CaptureTo` and `Running.StreamTo` return when their
  contexts end, including when a destination write blocks. (#16)
- `Running.Kill` returns when tmux accepts the termination request. (#16)
- `Session.Start` preserves output from commands that exit quickly on tmux
  versions before 3.7. (#16)
- Add `tmuxtest.ScriptedTmux` for testing callers without a real daemon.
  (#16)
- `Session`, `Window`, `Pane`, `Client`, `FormatValues` and `Snapshot` encode
  as JSON for inspection and reporting. (#16)
- Add `ServerOptions.CommandObserver` to report command timing, transport
  and outcomes without exposing arguments or output. (#16)
- Pane input, reset and capture operations report tmux refusals instead of
  succeeding against a missing pane. (#16)
- `ErrNotFound` replaces `ErrSnapshotNotFound` and also matches commands
  refused for a missing target. Update error comparisons. (#16)
- `NewServer` preserves non-ASCII text regardless of the caller's locale.
  (#16)
- `Server.CheckAlive` replaces the removed `Server.RaiseIfDead`. (#16)
- Time-valued options and `DisplayMessageRequest.Delay` use `time.Duration`;
  replace bare integers with values such as `250*time.Millisecond`. (#16)
- `FormatValues` decodes quoted braces emitted by newer tmux builds. (#16)
- Control connections and `Window.SelectLayout` use JSON layouts on tmux
  3.8 and newer to preserve pane placement. (#16)
- Session-scoped notification subscriptions work on tmux 3.8 and newer.
  (#16)
- `Window.NewWindow` recovers an existing window when `SelectExisting` is
  set on tmux 3.8 and newer. (#16)
- `PaneObservation` stays open when an unrelated session's window closes.
  (#16)
- Split failures include tmux's explanation on releases before 3.7. (#16)
- Zero-value object targets report `MissingTargetError` with the object kind
  and the resolver to use. (#16)
- `Window.SelectLayout` accepts unique preset prefixes and identifies the
  candidates when a prefix is ambiguous. (#16)
- Control notification streams distinguish an unexpected disconnection with
  `ErrControlStreamLost` from a clean end. (#16)
- `Server.Snapshot` and its listings return empty results for a server with
  no sessions. (#16)
- Positional commands, names, keys and values beginning with `-` remain
  caller text in direct operations and plans, without changing tmux flags.
  (#16)

## v0.0.1-alpha.7, workspace/v0.0.1-alpha.7, mcp/v0.0.1-alpha.10

### tmux

- Add `Server.LoadBufferFrom` and `Server.SaveBufferTo`, which stream a paste
  buffer out of an `io.Reader` and into an `io.Writer`, and `Pane.CaptureTo`,
  which writes a capture to an `io.Writer`. They carry any bytes at any size,
  where `Server.SetBuffer` is bounded by tmux's 16 KiB command limit and
  refuses NUL, and allocation does not grow with the payload. tmux gives a
  control client no stdin or stdout, so a `Connection`-bound value returns
  `ErrConnectionRequiresProcess`; `Server.LoadBuffer`, `Server.SaveBuffer` and
  `Pane.CaptureToFile` take a path and still run over a connection. (#14)
- `Server.LoadBuffer` and `Server.SaveBuffer` reject a `Path` of `-` by naming
  the streaming method to use instead of reporting that the runner exposes no
  process stdio. (#14)
- Add `Session.Run`, which runs a command in a window of its own, waits for it
  to exit, and returns its status and the screen it showed as `RunResult`. A
  nonzero status is a result rather than an error, and the window is removed
  unless `RunOptions.Keep` is set. `RunResult.Signal` is empty before tmux 3.3,
  which reports no signal for a dead pane. (#14)
- Add `Session.Start`, which returns a `Running` handle while a command is
  still going, with `Running.Wait`, `Running.StreamTo`, `Running.Kill` and
  `Running.Pane`. `StreamTo` copies what the command prints into an
  `io.Writer` and returns the same `RunResult` as `Wait`, so following a
  command needs no goroutine of the caller's. `Kill` sends SIGKILL to the
  process group, with tmux resolving the process id when it runs, and reports
  success when the pane has already gone. (#14)
- `Running.Wait` may be called more than once and concurrently, and a `Wait`
  whose context ended can be retried. It waits on tmux's signal and, on a
  widening interval, on whether the pane is dead and its command reaped, so a
  signal that never arrives cannot hold it until the caller's deadline. (#14)
- Add `ErrOutcomeUnrecorded`, which `Running.Wait` reports when a pane is dead
  and tmux has not recorded how its command ended. A pane reads as dead as
  soon as tmux closes its terminal, which is before the exit status can be
  read, so a command that failed is never reported as having exited zero.
  (#14)
- Add `Pane.Writer`, an `io.Writer` that types into a pane. Each newline is
  the Enter key. (#14)
- Add `PaneObservation.Reader`, an `io.Reader` over one pane's output after
  the observation's baseline. A lost observation ends it with
  `ErrPaneObservationLost` rather than `io.EOF`. (#14)
- Add `Notifications` range-loop iterators to `NotificationStream` and
  `PaneObservation`, matching `ControlClient.Notifications`. (#14)
- Add `NotificationStream.Subscribe` and `NotificationStream.Unsubscribe`,
  which arm tmux format subscriptions on an owned stream from a
  `SubscriptionRequest`, and `ControlNotification.Subscription`, which reads
  the `SubscriptionChange` they report. A pane-scoped subscription stops once
  that pane's process exits; scope at the window to observe pane death. (#14)

### tmuxq

- Add `Matching` and `MatchingSeq`, which apply a generated model filter to a
  slice or sequence and report the one error a filter can have. They replace
  the `Predicate` call followed by `Where` that a caller wrote before, and the
  `Filter` interface names what they accept without naming a model. (#14)

### examples

- Add `run-to-completion`, `pane-io` and `byte-streams`. (#14)
- `quickstart` now types through `Pane.Writer` and reads through
  `PaneObservation.Reader` instead of polling `Pane.Capture`, and its split
  pane runs `sh` so the example does not depend on the login shell's startup.
  (#14)

## v0.0.1-alpha.6, workspace/v0.0.1-alpha.6, mcp/v0.0.1-alpha.9

### Development

- Every CI job carries a timeout, so a job that stops making progress fails in
  minutes rather than running to GitHub's six-hour ceiling. (#12)
- A newer push to a pull request cancels the run it supersedes. Pushes to master
  keep their own group and still run concurrently. (#12)

### tmux

- Add `Server.WithProcessEnvironmentValue`, which derives a launch-only process
  environment while preserving the frozen executable and exact socket target.
  An entry such as `TMUX_TMPDIR` cannot retarget the derived handle. (#10)
- `Server.SetOption` and its siblings now name the scopes an option does carry
  when refusing it through a handle that does not. A session option such as
  `mouse` reported only `invalid option`, which reads as an option tmux does
  not have rather than the wrong receiver. (#10)

### internal/tools

`mcp-swap` points MCP clients at this checkout. It is a developer command and
ships in no release.

- `mcp-swap` precomputes every selected configuration and backup destination
  before the first write, rejects physical-target aliases, and rolls back
  writes in reverse order. Recovery binds configuration, backup, and state
  identities, bytes, and modes. (#10)
- `--dry-run` starts no build or server and writes no configuration, backup,
  cache, or state. (#10)
- `mcp-swap` supports all eight clients, including Pi and canonical `agy`
  (`antigravity` alias), reports a missing Pi adapter, and treats help as a
  successful query. (#10)
- `use` and `revert` now plan, stage, and commit a native client's own
  configuration as one transaction, recording what each swap replaced in a
  ledger with a file identity that detects edits made behind the tool's back. A
  partially applied swap reverts from that ledger rather than from memory. (#10)
- Add `detect`, which reports the executable and configuration file the tool
  recognises for each client, and `doctor`, which reads the swap state, the
  authentication each client would use, and any recovery artifact left behind,
  without writing anything. (#10)
- Add `use`, which takes the same selectors as `use-local` and states the server
  source it registers rather than implying a local checkout. (#10)
- Drop the MCP Go SDK dependency. The preflight handshake is written against
  the wire protocol, so the command no longer carries the released module's
  dependency set. (#10)
- Preflight no longer reports the pipe it closed alongside the reason a probe
  stopped; a timeout now names only the timeout. (#10)
- Fix staging a destination that does not exist yet under a symlinked ancestor,
  which every path under macOS's `TMPDIR` has. The planned path was held
  against a resolved parent, so the swap was refused with `destination changed
  while it was planned` before it wrote anything. A destination is now resolved
  whether or not it exists, as an existing one already was. (#10)

## v0.0.1-alpha.5, workspace/v0.0.1-alpha.5, mcp/v0.0.1-alpha.8

### tmux

- `NewServer` now reports construction errors, rejects invalid configuration,
  and freezes the executable, environment, working directory, and socket
  selection. The zero `Server` is invalid. (#9)
- `Server.Executable`, `Server.SocketSelection`, and `Server.WithSocketPath`
  expose and derive the frozen execution target without contacting tmux.
  `Server.SocketPath` now returns the resolved absolute path. (#9)
- Remove `CommandRunner`, `Engine`, `ControlPool`, `WithEngine`, the record
  `WithServer` methods, and `ServerOptions.Runner`. Use an owned `Connection`,
  re-resolve records on the target server, and use `ServerOptions.Binary` for
  executable fixtures. (#9)
- Add `Server.OpenControl`, `Session.OpenControl`, and
  `Server.NewSessionConnection` for owned control-mode execution. On tmux 3.2a
  through 3.5, destroying the attached session may close the connection
  according to `detach-on-destroy`. (#9)
- `ControlClient.Call` returns every reply frame from aliases that execute zero
  or multiple commands. `ControlClient.Cmd` now returns
  `ErrControlReplyCount` unless exactly one frame was produced. (#9)
- `Session`, `Window`, `Pane`, `Client`, and plan references now retain
  daemon identity. Values from a replaced daemon fail with
  `ErrDaemonReplaced`, and matching identifiers from different daemons no
  longer compare equal. (#9)
- `Server.OpenNotifications` and `Session.OpenNotifications` add owned,
  bounded notification streams. A full backlog drains its retained prefix
  before returning `ErrControlNotificationOverflow`. (#9)
- `NotificationOptions.PauseAfter` and `NotificationStream.ContinuePane` use
  tmux's per-pane hold when a reader falls behind. Held output is not replayed,
  so recapture pane content after continuing. (#9)
- `Pane.OpenObservation` adds a baseline plus a serialized, gap-checked
  notification reader. It permanently returns `ErrPaneObservationLost` when
  the pane leaves its window or the stream ends, preserving tmux's exit reason.
  (#9)
- `Plan.RunWith` marks every operation in an ambiguous grouped failure as
  `OpIndeterminate` and returns `ErrOutcomeUnknown`. The `Marked` planner and
  `Dispatch.Marked` are removed; use `Sequential` for exact attribution.
  (#9)
- `Plan.RunWith` also returns `ErrOutcomeUnknown` and marks a started
  subprocess operation `OpIndeterminate` when cancellation can no longer
  prove that tmux did not receive it. (#9)
- `Pane.SendKeySequence` sends an ordered key sequence in one tmux operation.
  (#9)

## v0.0.1-alpha.4, workspace/v0.0.1-alpha.4, mcp/v0.0.1-alpha.7

### tmux

- `NewSession` with `KillExisting` no longer kills a session whose name matches
  another session's identifier. Creating one could end that session, and end
  the server with it when it was the last.
- `HasSession` with `Pattern` false now answers for the name itself. `Pattern`
  true still accepts tmux's full target syntax.
- `NewSession` now rejects a session name containing a control character, a
  DEL, or malformed UTF-8. tmux accepted these before 3.7 and stored the name
  visibility-encoded.
- A control-mode connection no longer returns another command's reply. tmux
  writes a guard block for every command it runs, not only the client's own,
  and reading a stranger's shifted every later reply by one.
- `SelectLayout` now accepts `main-horizontal-mirrored` and
  `main-vertical-mirrored` on tmux 3.5 and newer.
- `RefreshClientRequest.RequestClipboard` now requires tmux 3.4, lowered from
  3.7.
- `FormatValues.SessionActive` reports tmux's `session_active`.
- A socket directory tmux refuses to use now returns `ErrNoServer` rather than
  an unrecognised command failure. The reason tmux gave is carried on the
  error.

## v0.0.1-alpha.3, workspace/v0.0.1-alpha.3, mcp/v0.0.1-alpha.6

### All modules

- Go 1.26 is now required, raised from 1.23. The minimum tracks upstream's
  support window, so it moves as releases age out. A consumer on an older Go
  cannot build, and `go get` passes the same minimum on to anything importing
  these modules. No exported identifier changed.
- tmux 3.7c no longer fails the key-binding compatibility check. It leaves
  stdout empty for a table's sole binding exactly as 3.7 through 3.7b do, and
  the check now expects that of it. The supported range is unchanged: 3.7c is
  not in the tested matrix, so nothing here claims to check it.

### tmux/tmuxtest

- Add `SuiteRootTagVariable`, naming the environment variable that tags a
  suite's temporary root. Packages run in parallel, so a test that spawns a
  child suite could not tell its child's root from a sibling binary's.

## v0.0.1-alpha.2, workspace/v0.0.1-alpha.2

- The alpha notice no longer uses GitHub's alert extension, which renders as
  literal text elsewhere. Documentation only; neither package changed.

## v0.0.1-alpha.1

First release.

### tmux

Sessions, windows, panes, and clients are typed values that never refresh
behind the caller: a record is what tmux said when it was asked. Every tmux
option and hook has a typed accessor reporting whether a value was set at that
level or inherited.

Filters compile to a predicate applied in Go, or push down to tmux's own format
evaluation. Errors are classified by what tmux refused, with `ErrNoServer`
separating "nothing is running" from "the question could not be answered".

Commands reach tmux by subprocess or by a control-mode connection, chosen per
server. `BENCHMARKS.md` reports what each costs.

The module imports only the standard library. It supports Go 1.23 and newer,
and tmux 3.2a through 3.7b.

### tmux/tmuxtest

A real tmux server for a test, isolated down to its socket, configuration, and
environment, and cleaned up with the test that created it — verified dead
rather than assumed.

Screen assertions poll rather than sleep, so a quick program costs milliseconds
and a slow one is still waited for. A failure reports the screen the pane last
held.

### tmuxq

Query helpers over slices of records, free of the tmux model.
