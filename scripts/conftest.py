"""Keep the test commands from leaving compiled files in the checkout.

The repository ignores no build output, because the generate check lists every
untracked file, so a `__pycache__` that a test run leaves behind is one to
commit by mistake.
"""

import os
import sys
from collections.abc import Callable
from contextlib import suppress
from pathlib import Path
from threading import Timer

import pytest

sys.dont_write_bytecode = True
# Scripts that tests start in a subprocess read the variable instead.
os.environ["PYTHONDONTWRITEBYTECODE"] = "1"


@pytest.fixture
def timeout_after_ready(
    monkeypatch: pytest.MonkeyPatch,
) -> Callable[[Callable[[float], bool]], None]:
    """Arm the cleanup timer after the fixture signals that its child started."""
    import bounded

    def install(wait_until_ready: Callable[[float], bool]) -> None:
        class ReadyTimer(Timer):
            def run(self) -> None:
                if not wait_until_ready(bounded.PROBE):
                    self.interval = 0.0
                super().run()

        monkeypatch.setattr(bounded, "Timer", ReadyTimer)

    return install


def pytest_unconfigure() -> None:
    """Remove the one compiled file written before the setting above took effect."""
    cache = Path(__file__).parent / "__pycache__"
    for compiled in cache.glob("conftest.*.pyc"):
        compiled.unlink()
    with suppress(OSError):
        cache.rmdir()
