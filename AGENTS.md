# AGENTS.md

Rules for this repository: `libtmux` for Go, a port of the Python library of
the same name. The library has no Python; only the support scripts under
`scripts/` are Python, and [.github/SCRIPTS.md](.github/SCRIPTS.md) governs
them. Elsewhere, a convention you recognise from that project (uv, ruff, ty,
pytest, doctests, NumPy docstrings) does not apply unless a file here says so.

Follow the conventions already in the tree, and keep a change scoped to what
was asked for.

## What is here

Six Go modules, each with its own `go.mod`, and the support scripts:

| Path | Module | What it is |
| --- | --- | --- |
| `.` | the tmux module | Server, sessions, windows, panes, options, hooks, formats, filters, snapshots, connections, and plans. No third-party Go dependencies; tmux is required at runtime. |
| `workspace/` | consumer | Loads tmuxp-style YAML workspaces and builds them |
| `mcp/` | consumer | Serves one tmux server to Model Context Protocol clients |
| `examples/` | consumer | Compiles the examples quoted in generated documentation |
| `benchmarks/` | tool | Prints what each way of reaching tmux costs |
| `internal/tools/` | developer tool | Rewires MCP clients without shipping in a release module |
| `scripts/` | Python tooling | `api-diff`, `ci-plan`, `drive-mcp`, `fuzz-targets`, `lane-tests`, `matrix` and `test-module`, one directory each with a README and tests, and `lib` for what they share; [CONTRIBUTING.md](.github/CONTRIBUTING.md) has the four checks |

Inside the tmux module, `tmuxq` holds model-free generics, `tmuxtest` gives
tests a real tmux server that cleans itself up, and `internal/` holds the
subprocess transport, the checked-in generators, and `internal/integration`.
`examples/` is a module of its own.

## Which policy applies

- Documentation, user-facing text, `CHANGELOG.md`, release notes, commit
  messages, doc comments, and source comments:
  [.github/WRITING.md](.github/WRITING.md), including the
  [example width rules](.github/WRITING.md#examples)
- Support scripts: what may stay, their language, layout and checks:
  [.github/SCRIPTS.md](.github/SCRIPTS.md)
- Building, testing, linting, the Go floor, the tmux matrix, and pull requests:
  [.github/CONTRIBUTING.md](.github/CONTRIBUTING.md)
- Design, planning, and pull request review decisions: [REVIEW.md](REVIEW.md)
- Anything under `mcp/`: [mcp/AGENTS.md](mcp/AGENTS.md)
- Reporting or assessing a vulnerability:
  [`libtmux/.github/SECURITY.md`](https://github.com/libtmux/.github/blob/main/SECURITY.md)

Each of those is the single home for its subject. Where a rule seems to be
stated twice, the file listed above is the one that governs.

## Change discipline

- Make the smallest coherent change that solves the verified problem; keep
  unrelated cleanup out of it.
- Reuse an existing file, helper, API, or test before adding a new one.
- Keep new APIs unexported until a caller outside the package needs them.
- Add a file only for a durable boundary — a distinct responsibility,
  independent reuse, or splitting an oversized module — not for a single-use
  helper or a one-line re-export.
- A passing gate is evidence only once it has been shown capable of failing.
  Pair a new test with a deliberate break that proves it bites.

## Go typing and error handling

Express contracts with concrete static Go types while matching the observable
tmux semantics the ports document at [libtmux.org](https://libtmux.org).
Operations that wait for or execute tmux take `context.Context` as their first
parameter, and types do not store a context outside `io.Reader` and `io.Writer`
stream adapters. Use typed option/request structs and immutable snapshot
records; restrict untyped `map[string]any` to explicit edge decoders rather
than the public object API, and keep `tmuxq` generic over slices and `iter.Seq`
without importing model packages.

Return `(T, error)` or `error` from fallible operations, wrapping each frame in
lowercase with `%w` and no trailing period so callers branch with `errors.Is`
and `errors.As`. Do not discard fallible results with `_ =`, widen typed fields
to `any`, or add `//nolint:` directives to silence `golangci-lint` or `go vet`
instead of fixing the cause.

## References

- [DESIGN.md](DESIGN.md) — the conventions this package holds itself to, and
  the bakeoff decisions behind them
- [CHANGELOG.md](CHANGELOG.md), [workspace/CHANGELOG.md](workspace/CHANGELOG.md)
  and [mcp/CHANGELOG.md](mcp/CHANGELOG.md) — one changelog for each published
  module; a change spanning modules goes in the root file
- [BENCHMARKS.md](BENCHMARKS.md) — what each way of reaching tmux costs
- Go doc comments: https://go.dev/doc/comment
- Go release notes, the model for the changelog: https://go.dev/doc/go1.24
- Python library: https://libtmux.git-pull.com/
- tmux manual: http://man.openbsd.org/OpenBSD-current/man1/tmux.1
