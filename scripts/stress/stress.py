#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.12"
# dependencies = []
# ///
"""Repeat real-tmux tests and write the events, failure rates and peak usage."""

import csv
import json
import os
import platform
import subprocess
import sys
import tempfile
import threading
import time
from collections import defaultdict
from collections.abc import Iterable, Mapping, Sequence
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from typing import TextIO

ROOT = Path(__file__).resolve().parents[2]
RUN_TESTS = ROOT / "scripts" / "test-module" / "run_tests.py"
sys.dont_write_bytecode = True
sys.path.insert(0, str(RUN_TESTS.parent))
sys.path.insert(0, str(ROOT / "scripts" / "lib"))

import bounded
from run_tests import MODULES

MODULE_TIMEOUT = 600
SAMPLE_INTERVAL = 2

type TestName = tuple[str, str]


def process_counts(table: str) -> tuple[int, int]:
    """Count distinct controlling terminals and live tmux processes in ps."""
    terminals: set[str] = set()
    processes = 0
    for row in table.splitlines():
        fields = row.split(maxsplit=2)
        if len(fields) != 3:
            continue
        terminal, state, command = fields
        if "Z" in state:
            continue
        if terminal.strip("?-"):
            terminals.add(terminal)
        if command in ("tmux: server", "tmux: client") or Path(command).name == "tmux":
            processes += 1
    return len(terminals), processes


def sample() -> tuple[int, int]:
    return process_counts(
        bounded.run(
            ["ps", "-axo", "tty=,stat=,comm="],
            capture_output=True,
            check=True,
            text=True,
            timeout=bounded.PROBE,
        ).stdout
    )


def peaks(done: threading.Event, initial: tuple[int, int]) -> tuple[int, int]:
    peak_terminals, peak_processes = initial
    while not done.wait(SAMPLE_INTERVAL):
        terminals, processes = sample()
        peak_terminals = max(peak_terminals, terminals)
        peak_processes = max(peak_processes, processes)
    return peak_terminals, peak_processes


def pty_limit() -> str:
    linux_maximum = Path("/proc/sys/kernel/pty/max")
    if linux_maximum.is_file():
        return linux_maximum.read_text(encoding="utf-8").strip()
    result = bounded.run(
        ["sysctl", "-n", "kern.tty.ptmx_max"], capture_output=True, text=True, timeout=bounded.PROBE
    )
    return result.stdout.strip() if result.returncode == 0 else ""


class Reports:
    """Keep distinct failing repetitions and each test's maximum duration."""

    def __init__(self) -> None:
        self.failures: dict[TestName, set[int]] = defaultdict(set)
        self.durations: dict[TestName, float] = {}

    def record(
        self,
        source: Iterable[str],
        events: TextIO,
        module: str,
        repetition: int,
        status: int | None,
    ) -> None:
        failed_tests: set[TestName] = set()
        failed_packages: set[str] = set()
        for line in source:
            try:
                parsed: object = json.loads(line)
            except json.JSONDecodeError:
                parsed = None
            event: dict[str, object] = (
                parsed
                if isinstance(parsed, dict)
                else {"Action": "output", "Output": line.rstrip("\n")}
            )
            events.write(json.dumps(event | {"module": module, "rep": repetition}) + "\n")
            package = event.get("Package", module)
            test = event.get("Test")
            elapsed = event.get("Elapsed")
            action = event.get("Action")
            if not isinstance(package, str):
                continue
            if action == "fail":
                if isinstance(test, str):
                    failed_tests.add((package, test))
                else:
                    failed_packages.add(package)
            if (
                action in ("pass", "fail")
                and isinstance(test, str)
                and isinstance(elapsed, (int, float))
            ):
                name = package, test
                self.durations[name] = max(self.durations.get(name, 0), elapsed)

        if status is None:
            self.failures[(module, "(module timeout)")].add(repetition)
        elif status and not (failed_tests or failed_packages):
            failed_packages.add(module)
        failed_packages.difference_update(package for package, _ in failed_tests)
        for name in failed_tests | {(package, "(package)") for package in failed_packages}:
            self.failures[name].add(repetition)


def run_module(
    module: str, repetition: int, environ: Mapping[str, str], reports: Reports, events: TextIO
) -> None:
    arguments = [sys.executable, str(RUN_TESTS), module, "-json", "-count=1"]
    with tempfile.TemporaryFile(mode="w+", encoding="utf-8", errors="replace") as output:
        try:
            result = bounded.run(
                arguments,
                env=environ,
                stdout=output.fileno(),
                stderr=output.fileno(),
                timeout=MODULE_TIMEOUT,
            )
            status = result.returncode
        except subprocess.TimeoutExpired:
            output.seek(0, os.SEEK_END)
            output.write(f"{module} exceeded its {MODULE_TIMEOUT} s deadline\n")
            status = None
        output.seek(0)
        reports.record(output, events, module, repetition, status)


def write_csv(path: Path, header: Sequence[str], rows: Iterable[Sequence[object]]) -> None:
    with tempfile.TemporaryDirectory(dir=path.parent) as scratch:
        staged = Path(scratch) / path.name
        with staged.open("w", encoding="utf-8", newline="") as handle:
            writer = csv.writer(handle)
            writer.writerow(header)
            writer.writerows(rows)
        staged.replace(path)


def write_test_reports(
    directory: Path, label: str, repetitions: int, reports: Reports
) -> tuple[list[tuple[str, int, int]], list[tuple[str, float]]]:
    failed = sorted(reports.failures.items(), key=lambda item: (-len(item[1]), item[0]))
    failures = [(" ".join(name), len(reps), repetitions) for name, reps in failed]
    durations = sorted(reports.durations.items(), key=lambda item: (-item[1], item[0]))
    slowest = [(" ".join(name), duration) for name, duration in durations[:25]]
    write_csv(
        directory / "stress-failures.csv",
        ("label", "test", "failed", "planned_repetitions"),
        ((label, *row) for row in failures),
    )
    write_csv(
        directory / "stress-durations.csv",
        ("label", "test", "longest_seconds"),
        ((label, *row) for row in slowest),
    )
    return failures, slowest


def table(header: Sequence[str], rows: Iterable[Sequence[object]]) -> str:
    records = [header, ["---"] * len(header), *rows]
    return "\n".join(
        "| " + " | ".join(str(cell).replace("|", "\\|") for cell in record) + " |"
        for record in records
    )


def run(
    directory: Path,
    label: str,
    repetitions: int,
    modules: Sequence[str],
    environ: Mapping[str, str],
) -> tuple[str, bool]:
    directory.mkdir(parents=True, exist_ok=True)
    limit = pty_limit()
    reports = Reports()
    runs: list[tuple[int, float, int, int, int, int]] = []
    with (
        (directory / "stress-events.jsonl").open("w", encoding="utf-8") as events,
        (directory / "stress-runs.csv").open("w", encoding="utf-8", newline="") as runs_file,
        ThreadPoolExecutor(max_workers=1) as sampler,
    ):
        runs_writer = csv.writer(runs_file)
        runs_writer.writerow(
            (
                "label",
                "repetition",
                "seconds",
                "controlling_terminals",
                "peak_controlling_terminals",
                "peak_tmux_processes",
                "tmux_processes",
                "pty_allocation_limit",
            )
        )
        runs_file.flush()
        failures, slowest = write_test_reports(directory, label, repetitions, reports)
        for repetition in range(1, repetitions + 1):
            done = threading.Event()
            started = time.monotonic()
            peak = sampler.submit(peaks, done, sample())
            try:
                for module in modules:
                    run_module(module, repetition, environ, reports, events)
                    events.flush()
                    failures, slowest = write_test_reports(directory, label, repetitions, reports)
            finally:
                done.set()
            peak_terminals, peak_processes = peak.result()
            terminals, processes = sample()
            row = (
                repetition,
                round(time.monotonic() - started, 3),
                terminals,
                max(peak_terminals, terminals),
                max(peak_processes, processes),
                processes,
            )
            runs.append(row)
            runs_writer.writerow((label, *row, limit))
            runs_file.flush()

    summary = "\n\n".join(
        (
            f"### Real-tmux suites on {label}, {repetitions} repetitions",
            table(("Test", "Failed", "Of"), failures) if failures else "No test failed.",
            table(
                (
                    "Repetition",
                    "Seconds",
                    "Peak controlling terminals",
                    "Peak tmux processes",
                    "Controlling terminals at end",
                    "tmux processes at end",
                ),
                (
                    (rep, elapsed, peak_terminals, peak_processes, terminals, processes)
                    for rep, elapsed, terminals, peak_terminals, peak_processes, processes in runs
                ),
            ),
            table(("Slowest test", "Longest seconds"), slowest[:10]),
        )
    )
    return summary, bool(failures)


def main() -> int:
    environ = os.environ.copy()
    raw_repetitions = environ.get("LIBTMUX_STRESS_REPEAT") or "10"
    try:
        repetitions = int(raw_repetitions)
        if not raw_repetitions.isascii() or not raw_repetitions.isdecimal() or repetitions < 1:
            raise ValueError(raw_repetitions)
    except ValueError:
        print(
            f"stress: LIBTMUX_STRESS_REPEAT must be a positive integer, got {raw_repetitions}",
            file=sys.stderr,
        )
        return 1
    modules = (environ.get("LIBTMUX_STRESS_MODULES") or ". workspace mcp").split()
    if not modules:
        print("stress: LIBTMUX_STRESS_MODULES is empty", file=sys.stderr)
        return 1
    if unknown := set(modules).difference(MODULES):
        print(f"stress: unknown module: {', '.join(sorted(unknown))}", file=sys.stderr)
        return 1
    directory = Path(environ.get("LIBTMUX_STRESS_OUT") or ".")
    label = environ.get("LIBTMUX_STRESS_LABEL") or platform.system()
    environ["TMUX_TMPDIR"] = environ.get("TMUX_TMPDIR") or "/tmp/libtmux-go-stress"
    try:
        Path(environ["TMUX_TMPDIR"]).mkdir(parents=True, exist_ok=True)
        summary, failed = run(directory, label, repetitions, modules, environ)
        print(summary)
        if summary_path := environ.get("GITHUB_STEP_SUMMARY"):
            with Path(summary_path).open("a", encoding="utf-8") as handle:
                handle.write(summary + "\n")
    except (OSError, subprocess.SubprocessError) as error:
        print(f"stress: {error}", file=sys.stderr)
        return 1
    return int(failed)


if __name__ == "__main__":
    sys.exit(main())
