"""Tests for run_tests.py: which examples each tmux release omits."""

import json
import re
import subprocess
import sys
from pathlib import Path

import pytest

import run_tests

SCRIPT = Path(run_tests.__file__)
ROOT = SCRIPT.parents[2]
TESTS = Path(__file__).parent


def install(directory: Path, name: str, source: str) -> None:
    """Install a stand-in program, run by the interpreter that runs the tests."""
    path = directory / name
    path.write_text(f"#!{sys.executable}\n{(TESTS / source).read_text()}")
    path.chmod(0o755)


def install_tmux(directory: Path, version: str) -> None:
    """Install a tmux that reports ``version``."""
    install(directory, "tmux", "fake_tmux.py")
    (directory / "tmux.version").write_text(version)


@pytest.fixture
def fakes(tmp_path: Path) -> Path:
    """A PATH holding a go that records its call, and a tmux that reports 3.5."""
    bin_directory = tmp_path / "bin"
    bin_directory.mkdir()
    install(bin_directory, "go", "fake_go.py")
    install_tmux(bin_directory, "3.5")
    return bin_directory


def invoke(fakes: Path, *argv: str, **environ: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        [sys.executable, str(SCRIPT), *argv],
        env={"PATH": str(fakes), **environ},
        capture_output=True,
        text=True,
        check=False,
    )


def test_a_release_without_the_feature_omits_its_examples(fakes: Path) -> None:
    result = invoke(fakes, "workspace", "-race", "-count=1")
    assert result.returncode == 0, result.stderr
    notice, call = result.stdout.splitlines()
    assert notice == "test-module: tmux 3.5; feature examples omitted: ^ExampleBuildInto$"
    assert json.loads(call) == {
        "argv": ["test", "-skip", "^ExampleBuildInto$", "-race", "-count=1", "./..."],
        "cwd": str((ROOT / "workspace").resolve()),
    }


def test_a_release_with_every_feature_omits_nothing(fakes: Path) -> None:
    install_tmux(fakes, "3.8")
    result = invoke(fakes, ".", "-count=1")
    assert result.returncode == 0, result.stderr
    assert json.loads(result.stdout) == {
        "argv": ["test", "-count=1", "./..."],
        "cwd": str(ROOT.resolve()),
    }


def test_a_tmux_that_hangs_on_version_is_reported_and_stopped(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    """``tmux -V`` has a limit, so a hung binary fails the run instead of holding the job."""
    hang = tmp_path / "tmux"
    hang.write_text(f"#!{sys.executable}\nimport time\ntime.sleep(30)\n")
    hang.chmod(0o755)
    monkeypatch.setattr(run_tests.bounded, "PROBE", 0.3)
    assert run_tests.run(["workspace"], {"LIBTMUX_TEST_TMUX": str(hang)}) == 1
    assert "cannot read the tmux version" in capsys.readouterr().err


def test_the_tmux_comes_from_libtmux_test_tmux_before_legacy_or_path(
    fakes: Path, tmp_path: Path
) -> None:
    legacy = tmp_path / "legacy"
    legacy.mkdir()
    install_tmux(legacy, "3.8")
    selected = tmp_path / "selected"
    selected.mkdir()
    install_tmux(selected, "3.3a")
    result = invoke(
        fakes,
        "mcp",
        LIBTMUX_TEST_TMUX=str(selected / "tmux"),
        LIBTMUX_TMUX=str(legacy / "tmux"),
    )
    assert "tmux 3.3a; feature examples omitted" in result.stdout
    assert "^Example_watchingAVisibleCommandAcrossTurns$" in result.stdout


@pytest.mark.parametrize("blank", ["", "   ", "\t\n"])
def test_a_blank_libtmux_test_tmux_falls_back_to_legacy_then_path(
    fakes: Path, tmp_path: Path, blank: str
) -> None:
    legacy = tmp_path / "legacy"
    legacy.mkdir()
    install_tmux(legacy, "3.3a")
    with_legacy = invoke(
        fakes,
        "mcp",
        LIBTMUX_TEST_TMUX=blank,
        LIBTMUX_TMUX=str(legacy / "tmux"),
    )
    assert "tmux 3.3a; feature examples omitted" in with_legacy.stdout

    from_path = invoke(fakes, "workspace", LIBTMUX_TEST_TMUX=blank, LIBTMUX_TMUX=blank)
    assert "tmux 3.5; feature examples omitted: ^ExampleBuildInto$" in from_path.stdout


@pytest.mark.parametrize(
    ("module", "version", "omitted", "kept"),
    [
        (".", "3.3a", ["ExampleControlClient_Send", "ExamplePane_CaptureToFile"], []),
        (".", "3.4", ["ExampleServer_OpenControl"], ["ExamplePane_CaptureToFile"]),
        (".", "3.5a", ["ExampleServer_OpenControl"], ["ExamplePane_CaptureToFile"]),
        (".", "3.6", ["ExampleRunning_StreamTo"], ["ExamplePane_CaptureToFile"]),
        (".", "3.7c", ["ExampleServerOptionEditor_SetTheme"], []),
        (".", "3.8", [], ["ExampleServerOptionEditor_SetTheme"]),
        (".", "3.7", [], ["ExampleServer_OpenControl", "ExamplePane_CaptureToFile"]),
        (".", "3.10", [], ["ExampleServer_OpenControl", "ExamplePane_CaptureToFile"]),
        (".", "next-3.9", [], ["ExampleServer_OpenControl"]),
        (".", "3.7c", ["ExampleSession_RunProgram", "ExampleSession_StartProgram"], []),
        (".", "3.8-rc", ["ExampleSession_RunProgram", "ExampleSession_StartProgram"], []),
        (".", "3.8", [], ["ExampleSession_RunProgram", "ExampleSession_StartProgram"]),
        (".", "3.30", [], ["ExampleSession_RunProgram", "ExampleSession_StartProgram"]),
        (".", "3.6", [], ["ExampleServer_Start", "ExampleServer_OpenControlled"]),
        ("workspace", "3.3a", ["ExampleBuildInto"], ["ExampleBuild"]),
        ("workspace", "3.7", [], ["ExampleBuildInto"]),
        ("examples", "3.3a", [], ["ExampleBuildInto"]),
    ],
)
def test_the_omitted_examples_follow_the_release(
    module: str, version: str, omitted: list[str], kept: list[str]
) -> None:
    """Check each name against the pattern as `go test -skip` reads it."""
    pattern = run_tests.skip_pattern(module, version)
    for name in omitted:
        assert pattern
        assert re.search(pattern, name), name
    for name in kept:
        assert pattern == "" or not re.search(pattern, name), name


def test_an_unknown_module_is_refused(fakes: Path) -> None:
    result = invoke(fakes, "typo")
    assert result.returncode == 1
    assert "test-module: unknown module: typo" in result.stderr
    assert result.stdout == ""


def test_a_module_is_required(fakes: Path) -> None:
    result = invoke(fakes)
    assert result.returncode == 2
    assert "usage: run_tests.py MODULE" in result.stderr


def test_a_tmux_that_cannot_report_stops_the_run(tmp_path: Path) -> None:
    result = invoke(tmp_path, ".")
    assert result.returncode == 1
    assert "cannot read the tmux version" in result.stderr


def test_the_modules_are_the_ones_go_work_uses() -> None:
    """Every module the scripts run has a go.mod, and the module at the root comes first."""
    assert run_tests.MODULES[0] == "."
    assert all((ROOT / module / "go.mod").is_file() for module in run_tests.MODULES)


def test_a_missing_go_is_one_line(fakes: Path) -> None:
    (fakes / "go").unlink()
    result = invoke(fakes, ".")
    assert result.returncode == 1
    assert result.stderr == "test-module: cannot run go: No such file or directory\n"
