# Code and architecture review (`libtmux/libtmux-go`)

Posture: `experimental` (pre-1.0 Go modules for tmux; align observable
semantics, target resolution, capability contracts, and error taxonomy with the
libtmux ports documented at [libtmux.org](https://libtmux.org) while expressing
APIs in standard-library Go idioms).

[Posture](https://github.com/libtmux/.github/blob/HEAD/CONTRIBUTING.md#posture)
defines `experimental`, `stable` and `private`.

Review the complete change against `<base>`, including untracked files. Report
all findings in one pass without editing files. Follow
[writing rules](.github/WRITING.md), [MCP rules](mcp/AGENTS.md), and the
organization [AI policy](https://github.com/libtmux/.github/blob/HEAD/AI_POLICY.md).

## 1. Layer ownership

| Layer | Packages and modules | Owns | Must not own |
| --- | --- | --- | --- |
| Domain and control client | `tmux/` | `Server`, `Session`, `Window`, `Pane`, immutable snapshots, `-C` control-mode connections, `Plan` execution, options, hooks, formats, generated filters, and typed errors | Third-party Go dependencies, stored `context.Context` fields on model types, YAML workspace schemas, or MCP tool framing |
| Generic query helpers | `tmuxq/` | Model-free generic filtering and cardinality helpers over slices and `iter.Seq` | Imports of `tmux` model types or subprocess execution |
| Transport and codegen | `tmux/internal/tmuxcmd`, `tmux/internal/generate` | Subprocess argv framing, UTF-8 client locale setup, output splitting, and checked-in model/option/format/`docs:` generation | Exported symbols or caller-specific business workflows |
| Outer consumer modules | `workspace/`, `mcp/` | tmuxp-style YAML workspace loader/CLI and detached-safe MCP server over `tmux` | Raw `tmux` subprocess workarounds for missing `tmux/` capabilities, modal interactive client UIs in `mcp/`, or checked-in `replace` directives in `mcp/go.mod` |
| Test harness, examples, and tools | `tmux/tmuxtest/`, `tmux/internal/integration/`, `examples/`, `benchmarks/`, `internal/tools/`, `scripts/` | `tmuxtest.Main` sandboxed `tmux -L <socket> -f /dev/null` lifecycles, compiled README examples, latency benchmarks, `mcp-swap`, and CI/matrix tooling | Touching ambient `TMUX` servers, leaking sockets, or pulling third-party dependencies into root `go.mod` |

### Changing the map

Do not `BLOCK` against `<base>:REVIEW.md`'s prior owner row when a pull request
migrates an invariant cleanly to a single owner, updates callers, generated
files (`go generate ./...`), tests, and `REVIEW.md` in the same diff, and states
the old and new owner in the pull request description. Weigh any
boundary-adapter or ownership-transfer counter-case before blocking on
placement.

### Rejected here

- **Caller workarounds in `workspace/` or `mcp/`**: extend `tmux/` when a
  consumer module needs a tmux capability, and check sibling single-command,
  `Plan`, and control-mode paths together.
- **Control-mode and subprocess lifecycle hazards**: check split-frame reads,
  octal escape decoding, `%begin`/`%end`/`%error` pairing, child process
  reaping, and `context.Context` cancellation cleanup. Reject fixed `time.Sleep`
  synchronization when format queries, `PaneObservation`, or `%end`
  notifications provide deterministic readiness.
- **Unsandboxed live tmux tests**: every package starting tmux must enter
  `tmuxtest.Main` (`tmux -L <socket> -f /dev/null` with `TMUX`, `TMUX_PANE`,
  and `LIBTMUX_SOCKET*` cleared) and tear down servers on exit.
- **Capability-claim drift, hand-edited generated blocks, or Python
  copy-paste**: `README.md` (`docs:` regions), `capabilities.json`, and
  `mcp/README.md` (`toolsindex`) may claim only implemented, tested features.
  Reject Python-era instructions (`mypy`, `## Python typing` on Go modules),
  discarded errors (`_ =`), and unpinned tmux version workarounds.
- **Silent partial multi-step failure**: when a `Plan`, workspace build, or
  batch MCP call spans multiple side effects, verify what state persisted if
  step `N` fails and what `%w`-wrapped error reaches callers before retry.

## 2. Regression baseline and decision

1. For bug fixes and behavioral changes, reproduce the failure on `<base>`
   against a real isolated `tmuxtest` server rather than a mocked owner. When a
   follow-up commit fixes a defect introduced earlier in the same open pull
   request that did not exist on `<base>`, cite `<pre_fix_head>` and prove the
   regression test fails there.
2. Verify that restoring modified non-test `.go` files and removing newly added
   production `.go` files makes the new test fail for the expected reason, then
   restore production files and pass the module gates (`gofumpt`,
   `golangci-lint`, `go vet`, `go test -race`, `go generate`, and `scripts/`).
   Track any temporary upstream workaround in `.github/workarounds.toml` when
   introduced.
3. Emit `BLOCK` or `NO FINDINGS` (plus optional non-blocking `NOTE` items).
   Every `BLOCK` must cite the file and broken rule or failing input, and state
   a concrete test, command, or code observation that would prove the finding
   wrong.

## 3. Verdict

These rules decide which findings block.

- **Base run**: A finding that code misbehaves shows its check run on `<base>`
  and on the change, with one line of output from each.
- **Existing and separate**: Behavior `<base>` already has does not block.
  Report it as a `NOTE`, unless the change adds a promise the behavior breaks;
  then the broken promise is the finding.
- **Unverified**: A gate nobody ran is unverified. Name the command that would
  run it. It holds the merge until someone runs it, and it does not make the
  verdict `BLOCK`.
- **Behavior defects**: A behavior defect blocks when a caller can reach it in
  a supported environment, or when it breaks a promise in the pull request
  description, a docstring, help text or the changelog. Otherwise it is a
  `NOTE`.
- **Checks and claims**: A weakened check, a rule written in a second place and
  a behavior claimed as tested with no test that bites block whether or not a
  caller reaches them.
