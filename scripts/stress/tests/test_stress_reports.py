"""Tests for the stress runner's reports."""

import csv
import io
import json
from collections.abc import Mapping
from pathlib import Path
from typing import TextIO

import pytest

import stress


def test_failed_repetitions_only_count_once() -> None:
    failure = '{"Action":"fail","Package":"api","Test":"TestWait","Elapsed":2.5}'
    package_failure = '{"Action":"fail","Package":"api"}'
    reports = stress.Reports()
    events = io.StringIO()
    reports.record([failure, failure, package_failure], events, ".", 1, 1)
    reports.record([package_failure, "compile error\n"], events, ".", 2, 1)
    reports.record(
        ['{"Action":"pass","Package":"api","Test":"TestWait","Elapsed":4.25}'], events, ".", 3, 0
    )

    assert reports.failures == {("api", "TestWait"): {1}, ("api", "(package)"): {2}}
    assert reports.durations == {("api", "TestWait"): 4.25}
    assert json.loads(events.getvalue().splitlines()[4]) == {
        "Action": "output",
        "Output": "compile error",
        "module": ".",
        "rep": 2,
    }


def test_ps_counts_unlabelled_tmux_without_zombies_or_labelled_clients() -> None:
    table = """? S tmux: server
? S tmux: client
? Z tmux: server
ttys000 S /opt/homebrew/bin/tmux
ttys000 S zsh
pts/0 S /bin/sh
?? S login
"""
    assert stress.process_counts(table) == (2, 2)


def test_run_writes_the_failure_and_peak_reports(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    def run_module(
        module: str,
        repetition: int,
        environ: Mapping[str, str],
        reports: stress.Reports,
        events: TextIO,
    ) -> None:
        if repetition == 1:
            reports.record(["could not start tmux\n"], events, module, repetition, 1)
        else:
            reports.record(
                ['{"Action":"pass","Package":"api","Test":"TestWait","Elapsed":4.25}'],
                events,
                module,
                repetition,
                0,
            )

    samples = iter([(0, 1), (1, 0), (3, 4), (2, 1)])
    monkeypatch.setattr(stress, "run_module", run_module)
    monkeypatch.setattr(stress, "sample", lambda: next(samples))
    monkeypatch.setattr(stress, "pty_limit", lambda: "512")

    summary = stress.run(tmp_path, "Linux, local", 2, ("mcp",), {})

    with (tmp_path / "stress-failures.csv").open(newline="", encoding="utf-8") as handle:
        assert list(csv.DictReader(handle)) == [
            {"label": "Linux, local", "test": "mcp (package)", "failed": "1", "repetitions": "2"}
        ]
    with (tmp_path / "stress-runs.csv").open(newline="", encoding="utf-8") as handle:
        rows = list(csv.DictReader(handle))
        assert [row["peak_ptys"] for row in rows] == ["1", "3"]
        assert [row["peak_tmux_servers"] for row in rows] == ["1", "4"]
        assert [row["tmux_servers"] for row in rows] == ["0", "1"]
        assert {row["ptmx_max"] for row in rows} == {"512"}
    assert "| mcp (package) | 1 | 2 |" in summary
    assert "| api TestWait | 4.25 |" in summary


def test_module_timeout_is_reported_after_a_test_failure(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    runner = tmp_path / "fake_run_tests.py"
    failure = '{"Action":"fail","Package":"api","Test":"TestWait"}'
    runner.write_text(
        f"import time\nfor _ in range(2):\n    print({failure!r}, flush=True)\ntime.sleep(30)\n",
        encoding="utf-8",
    )
    monkeypatch.setattr(stress, "RUN_TESTS", runner)
    monkeypatch.setattr(stress, "MODULE_TIMEOUT", 1)
    monkeypatch.setattr(stress, "sample", lambda: (0, 0))
    monkeypatch.setattr(stress, "pty_limit", lambda: "")

    summary = stress.run(tmp_path, "Linux", 2, ("mcp",), {})

    with (tmp_path / "stress-failures.csv").open(newline="", encoding="utf-8") as handle:
        rows = list(csv.DictReader(handle))
    assert [(row["test"], row["failed"], row["repetitions"]) for row in rows] == [
        ("api TestWait", "2", "2"),
        ("mcp (module timeout)", "2", "2"),
    ]
    assert "| mcp (module timeout) | 2 | 2 |" in summary
