# matrix

Runs every module's tests against each supported tmux release, one build at a
time. A maintainer runs it before a release; CI covers the same releases lane by
lane.

It needs a directory with `<version>/bin/tmux` for each release, at
`$LIBTMUX_TMUX_MATRIX` or `~/.local/share/libtmux-tmux-matrix`. Without one it
says so and exits 0, so a checkout with no builds still passes its other gates.

The releases are the supported entries of
[`.github/ci-matrix.txt`](../../.github/ci-matrix.txt), each run through
[`test-module`](../test-module).

## Install two releases with mise

On Linux or macOS, register [mise-tmux](https://github.com/libtmux/mise-tmux)
under the name `tmux`:

```console
$ mise plugins install tmux https://github.com/libtmux/mise-tmux#v0.1.0
```

Install the two releases in mise's default layout. The plugin builds 3.3a
from source and installs a prebuilt 3.8 binary. Its
[source build requirements](https://github.com/libtmux/mise-tmux/blob/v0.1.0/README.md#source-build-requirements)
list the tools needed for 3.3a.

```console
$ mise install tmux@3.3a tmux@3.8
```

From the repository root, run the benchmarks module against both binaries:

```console
$ LIBTMUX_TMUX_MATRIX="${MISE_DATA_DIR:-${XDG_DATA_HOME:-$HOME/.local/share}/mise}/installs/tmux" \
    LIBTMUX_MATRIX_REQUIRED=1 LIBTMUX_MATRIX_VERSIONS="3.3a 3.8" \
    LIBTMUX_MATRIX_MODULES=benchmarks uv run scripts/matrix/matrix.py
```

The runner checks each binary's version and reports two cells. Mise's
experimental `install_layout = "identity"` uses hashed directory names.
The runner expects `<version>/bin/tmux`. To run the full release matrix,
install every supported entry and follow the [contributor guide](../../.github/CONTRIBUTING.md)
with the version and module filters unset.

## Run the matrix

| Variable | Effect |
| --- | --- |
| `LIBTMUX_MATRIX_REQUIRED=1` | A missing directory or build fails, and every supported release runs |
| `LIBTMUX_MATRIX_VERSIONS` | Space-separated releases to run |
| `LIBTMUX_MATRIX_MODULES` | Space-separated modules to run |

The sweep never reaches the tmux you use: it runs without `TMUX`, `TMUX_PANE`
and `LIBTMUX_SOCKET*`, in a socket directory made for the run and removed after
it.

A socket left in that directory keeps it and fails the sweep. A cell that runs
past 600 s (`CELL_TIMEOUT`) fails with that reason, and everything it started is
killed. The slowest CI run of a lane step, which runs every module against one
build, took 248 s ([measurement](../lib/README.md)). The sweep prints a cell's
name before it starts, so a slow cell shows which one it is.

Run every module against every supported build found in the matrix:

```console
$ uv run scripts/matrix/matrix.py
```

Set `LIBTMUX_MATRIX_REQUIRED=1` in the environment of that command for a
release gate.

Run its tests:

```console
$ uv run --project scripts pytest scripts/matrix
```
