"""Tests for the stress runner's reports."""

import csv
import io
import json
import os
import signal
import subprocess
import sys
import time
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


def test_ps_counts_distinct_controlling_terminals_and_live_tmux_processes() -> None:
    table = """? S tmux: server
? S tmux: client
? Z tmux: server
ttys000 S /opt/homebrew/bin/tmux
ttys000 S zsh
pts/0 S /bin/sh
tty1 S /bin/sh
?? S login
"""
    assert stress.process_counts(table) == (3, 3)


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

    summary, failed = stress.run(tmp_path, "Linux, local", 2, ("mcp",), {})

    assert failed
    with (tmp_path / "stress-failures.csv").open(newline="", encoding="utf-8") as handle:
        assert list(csv.DictReader(handle)) == [
            {
                "label": "Linux, local",
                "test": "mcp (package)",
                "failed": "1",
                "planned_repetitions": "2",
            }
        ]
    with (tmp_path / "stress-runs.csv").open(newline="", encoding="utf-8") as handle:
        rows = list(csv.DictReader(handle))
        assert [row["controlling_terminals"] for row in rows] == ["1", "2"]
        assert [row["peak_controlling_terminals"] for row in rows] == ["1", "3"]
        assert [row["peak_tmux_processes"] for row in rows] == ["1", "4"]
        assert [row["tmux_processes"] for row in rows] == ["0", "1"]
        assert {row["pty_allocation_limit"] for row in rows} == {"512"}
    assert "| mcp (package) | 1 | 2 |" in summary
    assert "| api TestWait | 4.25 |" in summary
    assert "| Peak controlling terminals |" in summary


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

    summary, failed = stress.run(tmp_path, "Linux", 2, ("mcp",), {})

    assert failed
    with (tmp_path / "stress-failures.csv").open(newline="", encoding="utf-8") as handle:
        rows = list(csv.DictReader(handle))
    assert [(row["test"], row["failed"], row["planned_repetitions"]) for row in rows] == [
        ("api TestWait", "2", "2"),
        ("mcp (module timeout)", "2", "2"),
    ]
    assert "| mcp (module timeout) | 2 | 2 |" in summary


def stress_environ(tmp_path: Path, go_script: str) -> dict[str, str]:
    go = tmp_path / "go"
    go.write_text("#!/bin/sh\n" + go_script, encoding="utf-8")
    go.chmod(0o700)
    tmux = tmp_path / "tmux"
    tmux.write_text("#!/bin/sh\nprintf 'tmux 3.8\\n'\n", encoding="utf-8")
    tmux.chmod(0o700)
    return os.environ | {
        "PATH": str(tmp_path) + os.pathsep + os.environ["PATH"],
        "LIBTMUX_TEST_TMUX": str(tmux),
        "LIBTMUX_STRESS_MODULES": "mcp",
        "LIBTMUX_STRESS_REPEAT": "2",
        "LIBTMUX_STRESS_OUT": str(tmp_path / "reports"),
        "LIBTMUX_STRESS_LABEL": "fixture",
        "TMUX_TMPDIR": str(tmp_path / "sockets"),
        "GITHUB_STEP_SUMMARY": str(tmp_path / "summary.md"),
    }


@pytest.mark.parametrize(("first_action", "expected_status"), [("fail", 1), ("pass", 0)])
def test_cli_reports_all_repetitions_before_exiting(
    tmp_path: Path, first_action: str, expected_status: int
) -> None:
    first = json.dumps(
        {"Action": first_action, "Package": "api", "Test": "TestWait", "Elapsed": 2.5}
    )
    environ = stress_environ(
        tmp_path,
        'if [ ! -f "$STRESS_TEST_STARTED" ]; then\n'
        '    : > "$STRESS_TEST_STARTED"\n'
        f"    printf '%s\\n' '{first}'\n"
        f"    exit {expected_status}\n"
        "fi\n"
        """printf '%s\\n' '{"Action":"pass","Package":"api","Test":"TestWait","Elapsed":4.25}'\n""",
    ) | {"STRESS_TEST_STARTED": str(tmp_path / "first-repetition")}

    result = subprocess.run(
        [sys.executable, stress.__file__],
        env=environ,
        capture_output=True,
        text=True,
        timeout=10,
        check=False,
    )

    reports = tmp_path / "reports"
    with (reports / "stress-events.jsonl").open(encoding="utf-8") as handle:
        events = [json.loads(line) for line in handle]
    assert [(event["rep"], event["Action"]) for event in events] == [(1, first_action), (2, "pass")]
    with (reports / "stress-runs.csv").open(newline="", encoding="utf-8") as handle:
        assert [row["repetition"] for row in csv.DictReader(handle)] == ["1", "2"]
    failures = [("api TestWait", "1", "2")] if first_action == "fail" else []
    with (reports / "stress-failures.csv").open(newline="", encoding="utf-8") as handle:
        assert [
            (row["test"], row["failed"], row["planned_repetitions"])
            for row in csv.DictReader(handle)
        ] == failures
    assert (tmp_path / "summary.md").read_text(encoding="utf-8") == result.stdout
    assert result.returncode == expected_status, result.stderr


def test_interrupted_command_leaves_its_completed_module_reports(tmp_path: Path) -> None:
    ready = tmp_path / "second-module"
    directory = tmp_path / "reports"
    environ = stress_environ(
        tmp_path,
        'if [ "${PWD##*/}" = mcp ]; then\n'
        """    printf '%s\\n' '{"Action":"fail","Package":"api","Test":"TestWait","Elapsed":2.5}'\n"""
        "    exit 1\n"
        "fi\n"
        ': > "$STRESS_TEST_READY"\n'
        "sleep 15\n",
    ) | {
        "LIBTMUX_STRESS_MODULES": "mcp workspace",
        "STRESS_TEST_READY": str(ready),
    }
    with subprocess.Popen(
        [sys.executable, stress.__file__], env=environ, stderr=subprocess.PIPE, text=True
    ) as process:
        deadline = time.monotonic() + 10
        while not ready.exists() and process.poll() is None and time.monotonic() < deadline:
            time.sleep(0.01)
        process.send_signal(signal.SIGINT)
        try:
            _, diagnostic = process.communicate(timeout=10)
        finally:
            if process.poll() is None:
                process.kill()
    assert ready.exists(), diagnostic
    assert process.returncode == -signal.SIGINT, diagnostic

    with (directory / "stress-events.jsonl").open(encoding="utf-8") as handle:
        (failure,) = (json.loads(line) for line in handle)
    assert (failure["module"], failure["rep"], failure["Test"]) == ("mcp", 1, "TestWait")
    with (directory / "stress-failures.csv").open(newline="", encoding="utf-8") as handle:
        assert list(csv.DictReader(handle)) == [
            {"label": "fixture", "test": "api TestWait", "failed": "1", "planned_repetitions": "2"}
        ]
    with (directory / "stress-durations.csv").open(newline="", encoding="utf-8") as handle:
        assert list(csv.DictReader(handle)) == [
            {"label": "fixture", "test": "api TestWait", "longest_seconds": "2.5"}
        ]
    with (directory / "stress-runs.csv").open(newline="", encoding="utf-8") as handle:
        assert list(csv.DictReader(handle)) == []
    workflow = (stress.ROOT / ".github/workflows/stress.yml").read_text(encoding="utf-8")
    uploads = {
        line.strip().removeprefix("stress-out/")
        for line in workflow.splitlines()
        if line.strip().startswith("stress-out/")
    }
    assert uploads == {path.name for path in directory.iterdir()}
