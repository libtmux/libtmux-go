# Contributing

Thanks for looking. This repository holds six Go modules, and the gates below
are what a change has to pass.

This file is how we work. For how we write — doc comments, `CHANGELOG.md`,
release notes, commit messages, Markdown, source comments — follow
[WRITING.md](WRITING.md). For layer ownership, boundaries, and review rules,
read [`REVIEW.md`](../REVIEW.md). For anything under `mcp/`, read
[`mcp/AGENTS.md`](../mcp/AGENTS.md) as well; testing that server needs a real
client, which the Go tests do not provide. `scripts/drive-mcp/drive_mcp.py` is
one: it sends a plan of JSON-RPC calls to the built server over stdio.

## Getting set up

Install Go 1.26 or newer and tmux 3.3a or newer on `PATH`. The core module
uses the Go standard library and runs tmux as a subprocess. The contributor
checks use [uv](https://docs.astral.sh/uv/) to run each module's tests
against the selected tmux release and to check the support scripts.

The test harness gives each suite a temporary directory of its own and clears
`TMUX`, `TMUX_PANE`, and every `LIBTMUX_SOCKET*` variable from the test process.
`tmuxtest.Main` owns that setup and cleanup, including when sibling checkouts
run together, so the tests need no setup of your own. A command run from the
tree is another matter: `tmux-workspace` and `libtmux-mcp` pass tmux no socket
unless a flag, `LIBTMUX_SOCKET_PATH`, or `LIBTMUX_SOCKET` names one, so tmux
picks the server, which is the one you are working in. Keep the name of a socket
of your own in a `.env` at the root of the tree, which git ignores:

```console
$ printf 'LIBTMUX_SOCKET=libtmux-go-dev\n' > .env
```

Load it before running a command from the tree:

```console
$ set -a && . ./.env && set +a
```

## The gates

`go test ./...` stops at a module boundary, so every module is named one at a
time or it rots unchecked.

The linter is pinned in the tests workflow and a local install is commonly
older. `golangci-lint` typechecks against the toolchain's own export data, so
the two disagree in both directions: an older binary reports a newer Go's
packages as typecheck failures, and a newer one reports lints an older one has
no analyzer for. Run the pinned release before believing a clean local one:

```console
$ go run \
    github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.14.0 \
    run ./...
```

From the repository root, format, lint, vet and test the tmux module:

```console
$ gofumpt -w . && golangci-lint run ./... && go vet ./... && \
    uv run scripts/test-module/run_tests.py .
```

Run the same checks for each consumer and tool module from the repository root:

```console
$ (
    for module in examples workspace mcp benchmarks internal/tools; do
      (
        cd "$module" &&
        golangci-lint fmt ./... &&
        golangci-lint run ./... &&
        go vet ./...
      ) || exit 1
      uv run scripts/test-module/run_tests.py "$module" || exit 1
    done
  )
```

Run them with the workspace on, which is the only way they see the working
tree. `mcp` carries no `replace` directive — `go install` refuses a module that
does — so `GOWORK=off` swaps this repository's core for whatever release its
`require` names. Compiling current consumer source in that mode during ordinary
development confuses source compatibility with whether sibling releases have
already been published.

The repository keeps those claims separate. Workspace-on builds prove the
current source graph. `go mod tidy -diff` with the workspace off proves each
module's released dependency graph is standalone and tidy:

```console
$ go test \
    -run TestEveryModuleMetadataResolvesWithoutAWorkspace \
    ./tmux/internal/integration/
```

The module runner accepts ordinary `go test` flags after the module. It skips
fixed-output examples for features the selected tmux lacks. Capture-to-file
examples require 3.4, control examples require 3.7 and the theme example
requires 3.8. Ordinary tests still exercise version refusals. Tests that require
a qualified control client use `tmuxtest.RequireVersion`. The 3.3a workspace
and MCP subprocess paths have separate native checks. CI and the local
release matrix use the same runner.

Tests that need an older daemon beside a newer client read
`LIBTMUX_OPTIONAL_OLD_TMUX`, the path of a tmux 3.3a build, and skip without
it. The matrix lanes from 3.7 up export it and fail on a skip. After changing
`tmux/support_capabilities.go`, rewrite the capability manifest:

```console
$ LIBTMUX_EMIT_CAPABILITIES=1 go test ./tmux \
    -run TestTheCommittedManifestIsTheRegistry
```

The test that ties each workaround's fixed release to its releases reads the
tmux releases from the supported entries of `.github/ci-matrix.txt` and from
the registry. A new tmux release is known to it once it is listed there.

The lanes for 3.3a through 3.7 also name the tests that need exactly that
release and fail if one of them does not run and pass, so a test that only
skips there cannot go unnoticed. The 3.3a lane runs on every push; the others
run with the whole table.

To build the supported workspace examples from a local tmuxp v1.74.0
checkout, point the optional corpus test at its `examples` directory.

```console
$ LIBTMUX_TMUXP_EXAMPLES=/path/to/tmuxp/examples go -C workspace test \
    -count=1 \
    -v \
    -run '^TestBuildRunsEveryTmuxpExampleThatThisModuleSupports$'
```

The test uses `~/work/python/tmuxp/examples` by default and reports that path
when it skips. An explicitly selected directory must contain `.yaml` examples.
Copies of `env-variables.yaml` (a tmuxp script), `pane-shell.yaml` (conflicting
shell settings), and `plugin-system.yaml` (a Python plugin) that match the
files in `workspace/testdata/tmuxp` must return their recorded errors. Every
other `.yaml` file must parse. The test builds examples in native tmux when
their shells and environment variables are available.

The install gates run the documented version-suffixed commands, so they test
the latest published MCP server and workspace CLI rather than compiling current
source against old sibling releases:

```console
$ go test ./tmux/internal/integration/ -run TestLatestPublished
```

A `require` naming a module of this repository is a copy of a tag, so it is
checked against the tag list rather than against the other copies. Four of them
agreeing on one stale version is the failure that check exists for, and it is
the failure that happened:

```console
$ go test ./tmux/internal/integration/ \
    -run TestEveryRequirementNamesTheNewestRelease
```

### Publish sibling modules

Prepare the release commits on a branch based on current master. Publish the
tags in dependency order, then advance master once to the final commit.

1. At the core release commit, keep the consumers' requirements on the
   newest previously published versions. Run the full release matrix before
   publishing the core tag. Push that tag by itself and wait for its full
   native matrix. The root-tag run checks release tags reachable from its
   checkout and excludes the tag that started it from consumer requirements.
   To run the core and MCP suites at a root tag, set
   `LIBTMUX_ROOT_RELEASE_TAG` to that tag.
2. After the core version resolves from the Go module proxy, raise the core
   requirements in workspace, benchmarks and examples. Run workspace's
   suite with `GOWORK=off`, then push the workspace tag by itself. The MCP
   requirement is still on the previous core here. Leave master at its
   earlier commit while the release branch is in this state.
3. Raise MCP's one sibling requirement, the core module. Run the MCP
   suite with `GOWORK=off`, push its tag by itself and verify installation
   of that explicit version. [MCP release metadata](../mcp/REGISTRY.md)
4. With all three tags visible and the requirements updated, run the
   completed-release dependency check. Fast-forward master to the final
   MCP release commit in one push. The master gate compares pins with the
   newest visible release tags and still fails for any stale consumer.

Coverage has to name the core module rather than defaulting to the package under
test, because most of what exercises the core lives in `internal/integration`:

```console
$ uv run scripts/test-module/run_tests.py . \
    -coverpkg=./... \
    -coverprofile=coverage.out
```

Known vulnerabilities are checked per module, because each resolves its own
dependencies:

```console
$ for module in . examples workspace mcp benchmarks internal/tools; do
    (cd "$module" \
      && go run golang.org/x/vuln/cmd/govulncheck@v1.6.0 ./...) \
      || break
  done
```

It reports the standard library as well as dependencies, so it fails on a
toolchain behind the latest patch even when nothing here has changed. The lint
job requests a patched toolchain because the `stable` alias can lag behind a
Go security release. `mcp` is where it lands first, because the MCP SDK's
transports reach `crypto/tls` and `net/url`. Upgrade the toolchain rather than
suppressing the finding.

Generated code is checked in, so regenerate it and confirm the tree is
unchanged rather than trusting that it is. The Go in the READMEs is generated
too; [Generated documentation](#generated-documentation) has the markers.

Run generators in every module that owns them:

```console
$ for module in . mcp; do (cd "$module" && go generate ./...) || break; done
```

Then confirm that regeneration changed nothing:

```console
$ git diff --exit-code
```

The race detector is not optional before anything ships:

```console
$ uv run scripts/test-module/run_tests.py . -race -count=1
```

The support scripts are typed Python under `scripts/`, one directory each with
its tests, and [SCRIPTS.md](SCRIPTS.md) says what may stay. CI formats, lints,
type-checks and tests them; run the same four checks after changing one. Format
them:

```console
$ uv run --project scripts ruff format --check scripts
```

Lint them:

```console
$ uv run --project scripts ruff check scripts
```

Type-check them against the supported Python 3.12 floor:

```console
$ UV_PYTHON=3.12 uv run --project scripts --locked \
    ty check --project scripts --error-on-warning
```

Test them, with the doctests in each script:

```console
$ uv run --project scripts pytest scripts
```

One tmux is not enough. The supported range is a claim the README makes, and
a release can lack what another has. In tmux 3.4, `split-window -p` reads the
value of `-l` and fails with `size missing`, while 3.3a and 3.5 take `-p`; the
fix is [tmux commit bd29a48b5](https://github.com/tmux/tmux/commit/bd29a48b56ae649d425fd6939d60f75d79d767da),
released in 3.5. Everything above runs against `LIBTMUX_TEST_TMUX` when set,
falling back to `LIBTMUX_TMUX` and then whichever `tmux` is on `PATH`; an empty
or whitespace-only value counts as unset. Published `tmux`, `workspace`, and
`mcp` entrypoints ignore `LIBTMUX_TEST_TMUX` (`libtmux-mcp` keeps
`LIBTMUX_TMUX_BIN`). Use the module runner to test a selected build from the repository root:

```console
$ LIBTMUX_TEST_TMUX=/path/to/tmux uv run scripts/test-module/run_tests.py .
```

Run the supported releases before anything ships.

To install tmux releases side by side on Linux or macOS, follow the
[local matrix recipe](../scripts/matrix/README.md#install-two-releases-with-mise).
It uses the [mise-tmux plugin](https://github.com/libtmux/mise-tmux) and
runs one module on both 3.3a and 3.8.

`scripts/matrix/matrix.py` runs every compatible module suite against each
supported release, given a directory of tmux builds with `<version>/bin/tmux`
inside it, setting `LIBTMUX_TEST_TMUX` for each cell.

- Every module runs across the whole 3.3a-through-3.8 range, with the feature
  example omissions above.
- It sweeps in a fresh socket directory of its own and drops `TMUX`,
  `TMUX_PANE` and `LIBTMUX_SOCKET*`, so it never reaches the tmux you use.
- With no matrix directory it skips with an explanation, not a pass it did not
  earn.
- `LIBTMUX_MATRIX_REQUIRED=1` makes absence fail, for a release gate. Required
  mode checks every supported build unless `LIBTMUX_MATRIX_VERSIONS` narrows
  the run.
- A cell that runs past its limit fails with that reason.

```console
$ LIBTMUX_MATRIX_REQUIRED=1 uv run scripts/matrix/matrix.py
```

The old releases remain negative version-check fixtures. The rejected-version CI
job starts 3.0a, 3.1c, 3.2a and unpatched 3.3 daemons, then verifies that
ordinary commands, batches, plans and connection creation refuse them without
mutation. The 3.0a and 3.1c fixtures also run as clients, because a tmux older
than 3.2 has no `run-shell -C` for the version check and no `-N`. Run one
explicit fixture locally with a supported tmux on `PATH`. The stale-handle
proof also needs a 3.3a daemon within the old client's protocol compatibility:

```console
$ LIBTMUX_REJECTED_TMUX=/path/to/old/tmux \
    LIBTMUX_FLOOR_TMUX=/path/to/3.3a/tmux \
    go test ./tmux/internal/integration -run '^TestCoreMinimum'
```

### Example width

The [example rules](WRITING.md#examples) set an 80-column limit. CI runs the
shared width check against tracked files. Run the same revision locally from
the repository root:

```console
$ base=https://raw.githubusercontent.com/libtmux/.github; \
  pin=98091aefbfeef1dc556d5a561721f378794254cd; \
  uv run "$base/$pin/actions/check-example-width/check_example_width.py"
```

An exception names the exact line and the reason it needs to stay whole in
`.github/example-width.toml`.

### Generated documentation

Every Go block in a README is quoted from code a suite runs, by
`go generate`. Three markers do the quoting, each at column zero and closed by
`<!-- docs:end -->`:

| Marker | Quotes |
| --- | --- |
| `<!-- docs:file PATH -->` | a whole Go file, which a reader can paste and run |
| `<!-- docs:output PATH -->` | a text file, as what a program printed |
| `<!-- docs:NAME -->` | a named region of a Go file, as a fragment |

A fourth, `<!-- docs:checked PATH ... -->`, quotes nothing. It holds every code
span up to its `<!-- docs:end -->` to being text from one of the files it
names, which keeps an expression too short for a program of its own compiled
and run. A section headed by a code span must also state, in a span, what a
named file prints after that span and a colon.

`PATH` is slash-separated and relative to the repository root. A region is
named where it is written, and ends at the next `// docs:end`:

```text
	// docs:pane-wait given:ctx context.Context; pane tmux.Pane
	output, err := pane.OpenObservation(ctx)
	// docs:end
```

A region name is lowercase letters, digits, and hyphens, and is unique across
the repository. Shared leading tabs come off. `given:` lists the bindings the
region reads but does not create, as Go declarations separated by semicolons;
the generator prints them as the block's first line. The loop runs one way:
edit the source, then regenerate. A marker indented from column zero is not a
marker, and nothing reports it.

The tests in `tmux/internal/generate/docs` hold a page to its source:

- `TestPublishedMarkdownIsCurrent` fails when a generated block differs from
  what its source renders, so a hand edit and a forgotten `go generate` both
  fail without a clean tree to diff against.
- `TestPastedProgramsBuildAndRun` takes each `docs:file` block back out of the
  Markdown, builds it alone in an empty module, runs it with a hostile
  `~/.tmux.conf` as its own, and compares what it prints with the
  `docs:output` block beside it. It needs a tmux and fails without one. A
  program under `mcp/` or `workspace/` cannot be built that way without the
  network, so a test beside it runs it and compares its output, and this
  check holds it to being a single file.
- `TestCompleteAPIExamplesRunAlone` runs each `_complete` API reference
  example in its own module with `go test -count=1 -v example_test.go`.
- `TestPublishedRegionsCompileAlone` compiles each region alone with its
  `given:` list as its only bindings. A region under `mcp/` or `workspace/`
  is left to that module's suite instead, because compiling it alone would
  need the module's dependencies from the network; put it in a test or an
  `Example` that suite runs.
- `TestPublishedOutputIsComparedByATest` and
  `TestEveryExamplePagePublishesItsOutput` keep every published output tied to
  a test that compares it.
- `TestEveryRegionIsQuoted` fails on a region no document quotes.
- `TestCheckedSpansAppearInTheirSource` fails on a code span in a
  `docs:checked` block that is not in the files the block names, and on a
  section that states another result than the one its heading printed.
- `TestEveryREADMEFenceIsGeneratedOrPermitted` allows a README only
  `console`, `text`, `bibtex`, `json`, and `yaml` blocks by hand.
- `TestEveryLinkLabelIsDefined` fails on a reference-style link label a
  README uses without defining, or defines without using.
- `TestReferenceLinksNameExportedAPI` holds every link to
  `libtmux.org/en/go/latest/reference/` to an identifier this module exports.
  The site names a page for the package, then the identifier, then a method
  or field of it, lowercased and joined by hyphens: `tmux-panefilter-active`.

The index of tools in `mcp/README.md` is generated too, by
`go -C mcp generate ./...`, between `<!-- toolsindex -->` and
`<!-- toolsindex:end -->`. `TestREADMEToolLinksNameAdvertisedTools` in the
`mcp` module holds every tool page that README links to a tool the server
advertises.

An example program takes one of two shapes. One a README quotes whole builds
its own server with `ConfigFile: os.DevNull`, using a socket in a new temporary
directory or an unused socket name, and is tested with `exampletest.Program`.
One that shows a fragment takes its
server as `run(ctx, server)` and is tested with `exampletest.Server`. Both
compare standard output with `output.txt` exactly, so an example prints only
what every machine prints alike. An example that types into a pane also runs
under `exampletest.SlowShell`, where the shell's first prompt arrives after
the typing, and `exampletest.MuteShell`, where only the terminal's echo can
answer.

### The language floor

The floor tracks upstream's support window, so it moves. Five places state it
and all five have to agree: the `go` directive in each module's `go.mod`, the
one in `go.work`, `run.go` in every module's `.golangci.yml`, the version matrix
in the tests workflow, and the claim README.md makes. `go build` will not catch
a disagreement — the `go` directive does not gate standard library APIs.
`go vet` does, reporting `X requires goN.M or later`, which is why vet runs
ahead of the tests in CI.

Raising the floor unlocks syntax, and two tools find it. Neither alone is
enough.

`golangci-lint`'s modernize linter reports what is available at the version
`run.go` names, and gates it, so the older forms cannot come back. It does not
carry every analyzer `go fix` has — `errorsastype` is one it lacks — so a clean
lint run is not proof there is nothing left.

`go fix` has the full set, but a whole-package `go fix ./...` silently drops
fixes that conflict within a package and then reports nothing on a second pass,
so it reads as converged while leaving rewrites behind. Applying one analyzer
at a time with `go fix -<analyzer>` does not.

## What CI covers

CI runs Linux, including WSL, and compiles and tests executable lookup on
Windows. macOS is supported on a best-effort basis. The real-tmux suites run
weekly on macOS and Ubuntu in the [stress workflow](workflows/stress.yml).

A push or pull request tests the oldest and the newest supported tmux. The
whole table, tmux master and the refused releases run for a `v*` tag and for a
dispatch with `scope=full`. `.github/ci-matrix.txt` lists the releases and Go
toolchains, and `scripts/ci-plan/ci_plan.py` turns it into the matrices. The
`required` job is the one check that passes only when every planned job did.
`scripts/lane-tests/lane_tests.py` runs the tmux lanes' test steps, and
`scripts/api-diff/api_diff.py` reports the exported API difference since each
module's last tag. `scripts/fuzz-targets/fuzz_targets.py` runs the `fuzz` job's
targets and fails when one no longer exists.

Before tagging a release, run the whole table on its release commit and
wait for it to pass. For a hosted check, dispatch the release branch at
the commit that will carry the root tag.

```console
$ gh workflow run tests.yml \
    --ref release-candidate \
    -f scope=full
```

### Running CI against any tmux

Dispatch the `tests` workflow on any branch to run it against tmux versions,
tags, branches or commits of github.com/tmux/tmux, and against other Go
versions:

```console
$ gh workflow run tests.yml \
    --ref my-branch \
    -f scope=custom \
    -f tmux-ref=a1b2c3d4e5f60718293a4b5c6d7e8f9012345678 \
    -f go-version=1.26 \
    -f tmate=on-failure
```

`tmux-ref` takes a comma-separated list. `tmate` opens a session on the one
lane that runs, so it needs a single `tmux-ref` and at most one `go-version`,
and it connects only the account that started the run.

### Native tmux in CI

The tmux release matrix and rejected-version jobs use
[libtmux/setup-tmux](https://github.com/libtmux/setup-tmux), pinned to a full
commit SHA, and every `apt-get` call uses the
[apt-get action](https://github.com/libtmux/.github/tree/main/actions/apt-get)
of `libtmux/.github`. Neither lives in this repository. The `setup-tmux` README
covers what the action does: prebuilt release binaries and source builds,
checksum pins, how a tag, branch, or commit resolves to one commit, the cache
identity, and how a restored build is validated. A new release's checksum, or a
change to either action, goes to its repository; then move the pins in
`.github/workflows/tests.yml` to the new commit.

A validated installation is saved before the module suites run. GitHub caches
are immutable: repairing an invalid exact hit fixes the current job but cannot
overwrite that entry. Never add a broad restore-key fallback for native
binaries.

## Where a test goes

`tmux/internal/integration` holds the tests that drive a real tmux through the
public API. Everything else stays beside the code it tests, and the split is not
a preference:

- Reaches an unexported identifier — stays, because only a test in the package
  can see it.
- Declares an `Example` — stays, because pkg.go.dev renders examples only from
  the package's own directory.
- Parses the package's source, or asserts the surface compiles — stays, because
  it is a structural gate on the package rather than a test of tmux.
- Starts a tmux server — goes to `internal/integration`.

Wherever a package can start tmux, its `TestMain` returns
`tmuxtest.Main(m)`. Without it the test process keeps the `TMUX`, `TMUX_PANE`,
and `LIBTMUX_SOCKET*` of whoever ran it, and a command that names no socket
reaches that person's own server.
`TestEveryPackageThatStartsTmuxEntersTheSandbox` fails on a package that
imports the tmux client, or runs an executable named `tmux`, without one.

An `Example` must end in an output comment. Without one Go compiles it and never
runs it, so it renders on the package page exactly like a working example while
being free to be wrong. `TestEveryExampleRuns` fails on any that does not, and
its allowlist is for examples that genuinely cannot assert — not a place to park
one nobody has converted.

The other modules are separate module graphs, so `./...` in the tmux module
reaches none of them. Each has to be named explicitly or it rots unchecked.
`examples/` is one of them: it is a module of its own so that an example
reaching for a dependency can never put that dependency in the tmux module's
`go.mod`, which is what keeps the core free of third-party Go dependencies.

## Flaky, or broken?

Some real-tmux tests are load-sensitive. Rerun a failure in isolation and
compare the test and its diagnostics across repetitions. If tmux reports
`no server running`, check whether the fixture started or lost its server.

macOS: see [MACOS_CI.md](MACOS_CI.md).

## Done means

Every gate above passes, in every module rather than only the one that changed,
and:

- New exported behaviour carries an `Example` ending in an output comment.
- Anything a caller can observe has an entry under `## Unreleased` in the
  `CHANGELOG.md` of the module it changes. [WRITING.md](WRITING.md#changelog)
  says which file that is.

Nothing checks that an entry exists.
`TestEveryPublishedModuleKeepsAChangelog` fails only when a published module
loses its changelog or its `## Unreleased` heading. A change that reaches a
caller and leaves no changelog entry is not finished.

## Stable release notes

Use one GitHub Release on the root tag for each stable Go release. Name all
three module tags in the body and link the changelog section at each tag,
using the [v0.1.3 draft](release-notes/v0.1.3.md) as the format.

After publishing, start at the Releases page and find the stable entry by
its root tag. Check that the entry links the core, workspace and MCP notes,
and that each link opens the named version's section. Resolve each Go
module at the version displayed in the entry. Record both checks in the
release handoff because GitHub Release records and Go module tags are
published separately.

## Pull requests

One subject per pull request. Unrelated cleanup found along the way belongs in
its own commit, and usually in its own pull request.

Commit format is in [WRITING.md](WRITING.md). The constraints every change is
held to — scope, reuse, and the rule that a new test is paired with a
deliberate break proving it bites — are in [`AGENTS.md`](../AGENTS.md) and
[`REVIEW.md`](../REVIEW.md).

For bug fixes and behavioral changes (against `origin/master`, or
`<pre_fix_head>` when fixing a defect introduced earlier in the same pull
request), temporarily restore modified non-test `.go` files and remove newly
added production `.go` files while keeping `*_test.go` and `tmuxtest/` intact
(switching directory when the test lives in a consumer module):

```console
$ : "${BITE_TEST:?set BITE_TEST to the regression test}" && \
  wt=$(mktemp -d) && \
  git worktree add --quiet --detach "$wt" HEAD && \
  ( cd "$wt" && \
    base=${BITE_BASE:-origin/master} && \
    git diff --name-only --no-renames "$base" HEAD | \
    grep -E '\.go$' | \
    grep -Ev '_test\.go$|(^|/)tmuxtest/' \
      > bite.files && \
    git restore --source="$base" --worktree \
      --pathspec-from-file=bite.files && \
    { go test -run "$BITE_TEST" ./... 2>&1 | tee bite.log; \
      grep -E '--- FAIL: ' bite.log | \
        grep -F -- "$BITE_TEST"; } ); \
  bite=$?; \
  git worktree remove --force "$wt"; \
  test "$bite" -eq 0
```

This runs in a disposable `git worktree` at `HEAD`, so the checkout and any
uncommitted edit stay untouched; commit the change first. Set `BITE_TEST` to
the test function's name, such as `TestSplitWindow`. `BITE_BASE` defaults to
`origin/master`; set it to the pre-fix commit when the defect was introduced
earlier in the same pull request. The command succeeds only when the runner
reports that test as failed, and it prints the failure line. A missing runner,
a build error or an import error prints no such line, so it is not a bite.
Check that the printed failure is the assertion that describes the defect.
