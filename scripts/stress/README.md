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

Use a separate `TMUX_TMPDIR` for concurrent runs on one machine. The module
runner skips fixed-output examples whose features are absent on the selected
tmux release.

The report counts the repetitions in which each test fails. A build failure
or crash without a failing test counts against its package. A module timeout
has its own row, including when tests already failed in that repetition.
The run records the longest time for each of the 25 slowest tests and samples
PTY and tmux process counts every two seconds. Find the events in
`stress-events.jsonl` and the tables in `stress-failures.csv`,
`stress-durations.csv` and `stress-runs.csv`. The workflow uploads the three
tables. Test failures appear in the report, so all repetitions can finish.
