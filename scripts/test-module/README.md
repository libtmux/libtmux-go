# test-module

Runs one module's `go test`, leaving out the `Example` functions that print a
feature the tmux release lacks. An `Example` has no `t.Skip`, so
`go test -skip` names it instead.

The `tests` workflow runs it for each module and each tmux lane, and
[`matrix`](../matrix) runs it for each build in a matrix. The tmux that decides
is `$LIBTMUX_TEST_TMUX`, else `$LIBTMUX_TMUX`, else `tmux` on `PATH`; an empty
or whitespace-only value counts as unset.

Modules are the directories in the `use` block of `go.work`. The runner omits
the control examples below tmux 3.7 and the root module's theme example
below 3.8. It compares release numbers, so tmux 3.10 runs both. Flags after
the module go to `go test`.

`tmux -V` has a 10 s limit (`bounded.PROBE`), so a hung binary fails the run
with the cannot-read-the-version message.

Test the `workspace` module with the race detector:

```console
$ uv run scripts/test-module/run_tests.py workspace -race -count=1
```

Run its tests:

```console
$ uv run --project scripts pytest scripts/test-module
```
