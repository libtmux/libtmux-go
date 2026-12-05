# Repeat the real-tmux tests

The `stress` workflow runs this script weekly on macOS and Ubuntu. Maintainers
can run the same suites locally with a chosen tmux binary.

```console
$ LIBTMUX_TEST_TMUX=/opt/tmux/bin/tmux LIBTMUX_STRESS_REPEAT=3 \
    uv run scripts/stress/stress.py
```

| Variable | Default |
| --- | --- |
| `LIBTMUX_STRESS_REPEAT` | 10 repetitions |
| `LIBTMUX_STRESS_MODULES` | `. workspace mcp` |
| `LIBTMUX_STRESS_OUT` | Current directory |
| `LIBTMUX_STRESS_LABEL` | Operating system |
| `TMUX_TMPDIR` | `/tmp/libtmux-go-stress` |

Use separate `TMUX_TMPDIR` and `LIBTMUX_STRESS_OUT` directories for concurrent
runs on one machine. The module runner skips fixed-output examples whose
features are absent on the selected tmux release.

The report counts the repetitions in which each test fails. A build failure
or crash without a failing test counts against its package. A module timeout
has its own row, including when tests already failed in that repetition.
Each finished module appends to `stress-events.jsonl` and updates
`stress-failures.csv` and `stress-durations.csv`. The duration table keeps
the longest time for each of the 25 slowest tests. After interruption,
`planned_repetitions` still shows the requested repeat count.

`stress-runs.csv` gets one row per finished repetition. The sampler uses
`ps` every two seconds to count distinct controlling terminals and live
tmux processes visible to it. A PTY held open without a controlling process
does not appear in the terminal count. `pty_allocation_limit` records the
system's separate limit on PTY allocations.

The script finishes every repetition and writes the summary before exiting
with status 1 if it recorded any failures. The workflow uploads the event log
and all three tables even when the stress step fails.
