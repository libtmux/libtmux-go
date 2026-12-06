#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.12"
# dependencies = []
# ///
"""Plan the tmux lanes of the tests workflow.

    ci_plan.py          read .github/ci-matrix.txt, the event and the dispatch
                        inputs, and write the matrices to $GITHUB_OUTPUT
    ci_plan.py verify   read NEEDS_JSON and ALLOW_SKIPPED, and fail unless
                        every job the plan put in scope succeeded

A push or pull request runs the first and last supported release. The whole
table, the development lanes and the refused releases run for a tag push and
for a dispatch with scope=full. A dispatch with scope=custom runs the tmux
versions, tags, branches or commits it names.

Inputs reach this script only through the environment: INPUT_SCOPE,
INPUT_TMUX_REF, INPUT_GO_VERSION, INPUT_OS and INPUT_TMATE. A push or pull
request ignores them. CI_MATRIX names another manifest, for the tests.
"""

import json
import os
import re
import subprocess
import sys
from collections.abc import Mapping, Sequence
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, NoReturn

# Importing a shared module must not leave a __pycache__ in the checkout.
sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))

import bounded
from releases import is_release, release_key

MANIFEST = Path(__file__).resolve().parents[2] / ".github" / "ci-matrix.txt"
ROOT = Path(__file__).resolve().parents[2]

REF = re.compile(r"[A-Za-z0-9._/-]{1,64}")
TOOLCHAIN = re.compile(r"[A-Za-z0-9._-]{1,32}")
COMMIT = re.compile(r"[0-9a-f]{40}")

RUNNERS = ("ubuntu-latest", "ubuntu-24.04", "ubuntu-22.04", "ubuntu-24.04-arm")
TMATE_MODES = ("off", "before-tests", "on-failure")
ALL_MODULES = (".", "examples", "workspace", "mcp", "benchmarks", "internal/tools")
SMALL_MODULES = ("examples", "workspace", "benchmarks", "internal/tools")
SCRIPT_INFRA_PREFIXES = (
    "scripts/ci-plan/",
    "scripts/lane-tests/",
    "scripts/test-module/",
    "scripts/lib/",
)


class PlanError(Exception):
    """A plan or a verification the inputs make impossible."""


def die(message: str) -> NoReturn:
    raise PlanError(message)


def valid_ref(text: str) -> bool:
    """Report whether text may name a tmux version, tag, branch or commit.

    A name that starts with a dash would read as a git option.

    >>> valid_ref("3.3a"), valid_ref("feature/x"), valid_ref("-abc"), valid_ref("3.8;id")
    (True, True, False, False)
    """
    return REF.fullmatch(text) is not None and not text.startswith("-")


def valid_toolchain(text: str) -> bool:
    """Report whether text may name a Go toolchain.

    >>> valid_toolchain("1.26"), valid_toolchain("stable"), valid_toolchain("-1.26")
    (True, True, False)
    """
    return TOOLCHAIN.fullmatch(text) is not None and not text.startswith("-")


def split_list(text: str, label: str) -> list[str]:
    """Split a comma-separated input into its distinct items, in order.

    An empty item is an error: it is how a stray comma would otherwise vanish
    from the plan.

    >>> split_list(" 3.7 , master,3.7", "tmux-ref")
    ['3.7', 'master']
    >>> try:
    ...     split_list("3.8,", "tmux-ref")
    ... except PlanError as error:
    ...     print(error)
    tmux-ref has an empty item: 3.8,
    """
    if not text.strip():
        die(f"{label} is empty")
    items: list[str] = []
    for raw in text.split(","):
        item = raw.strip()
        if not item:
            die(f"{label} has an empty item: {text}")
        if item not in items:
            items.append(item)
    return items


@dataclass
class Manifest:
    """The releases and toolchains CI runs, read from .github/ci-matrix.txt."""

    supported: list[str] = field(default_factory=list)
    refused: list[str] = field(default_factory=list)
    development: list[str] = field(default_factory=list)
    go_versions: list[str] = field(default_factory=list)
    control: str = ""


def parse_manifest(text: str) -> Manifest:
    """Read a manifest: one `kind value` entry per line, `#` starting a comment.

    >>> parse_manifest("supported 3.3a\\nsupported 3.8\\ncontrol 3.7\\ngo 1.26\\n").supported
    ['3.3a', '3.8']
    """
    manifest = Manifest()
    for line in text.splitlines():
        fields = line.split("#", 1)[0].split()
        if not fields:
            continue
        if len(fields) != 2:
            die(f"malformed manifest line: {line.split('#', 1)[0]}")
        kind, value = fields
        match kind:
            case "go":
                if not valid_toolchain(value):
                    die(f"manifest names an invalid toolchain: {value}")
                if value in manifest.go_versions:
                    die(f"manifest repeats go {value}")
                manifest.go_versions.append(value)
            case "control":
                if not valid_ref(value):
                    die(f"manifest names an invalid tmux ref: {value}")
                if not is_release(value):
                    die(f"manifest names a control release that is not a tmux release: {value}")
                if manifest.control:
                    die("manifest names two control releases")
                manifest.control = value
            case "supported" | "refused" | "development":
                if not valid_ref(value):
                    die(f"manifest names an invalid tmux ref: {value}")
                if value in (*manifest.supported, *manifest.refused, *manifest.development):
                    die(f"manifest repeats tmux {value}")
                match kind:
                    case "supported":
                        manifest.supported.append(value)
                    case "refused":
                        manifest.refused.append(value)
                    case _:
                        manifest.development.append(value)
            case _:
                die(f"manifest has an unknown kind: {kind}")
    if not manifest.supported:
        die("manifest lists no supported tmux release")
    if not manifest.go_versions:
        die("manifest lists no Go toolchain")
    if not manifest.control:
        die("manifest names no control release")
    return manifest


@dataclass(frozen=True)
class PathScope:
    """Jobs and modules selected from changed paths."""

    test_modules: tuple[str, ...]
    lint_modules: tuple[str, ...]
    tmux_modules: tuple[str, ...]
    run_scripts: bool
    run_generated: bool
    run_api_diff: bool
    run_windows: bool
    run_fuzz: bool


FULL_PR_SCOPE = PathScope(
    test_modules=ALL_MODULES,
    lint_modules=ALL_MODULES,
    tmux_modules=ALL_MODULES,
    run_scripts=True,
    run_generated=True,
    run_api_diff=True,
    run_windows=True,
    run_fuzz=True,
)


def ordered_modules(selected: set[str]) -> tuple[str, ...]:
    """Return selected modules in repository order."""
    return tuple(module for module in ALL_MODULES if module in selected)


def build_test_groups(modules: Sequence[str]) -> list[dict[str, object]]:
    """Group selected Go modules into balanced CI test jobs."""
    selected = set(modules)
    groups: list[dict[str, object]] = []
    if "." in selected:
        groups.append({"name": "core", "modules": ["."]})
    if "mcp" in selected:
        groups.append({"name": "mcp", "modules": ["mcp"]})
    small = [module for module in SMALL_MODULES if module in selected]
    if small:
        name = "consumers" if len(small) > 1 else small[0].replace("/", "-")
        groups.append({"name": name, "modules": small})
    return groups


def read_changed_files(environ: Mapping[str, str], root: Path = ROOT) -> list[str] | None:
    """Return changed repository paths when available, or None to fail safe to full scope."""
    if "CHANGED_FILES" in environ:
        files = [line.strip() for line in environ["CHANGED_FILES"].splitlines() if line.strip()]
        return files or None
    base_sha = environ.get("PR_BASE_SHA", "").strip()
    if not base_sha or not COMMIT.fullmatch(base_sha):
        return None
    try:
        result = bounded.run(
            ["git", "diff", "--name-only", base_sha, "HEAD"],
            cwd=root,
            capture_output=True,
            text=True,
            timeout=10,
            check=False,
        )
    except (OSError, subprocess.SubprocessError):
        return None
    if result.returncode != 0:
        return None
    files = [line.strip() for line in result.stdout.splitlines() if line.strip()]
    return files or None


def classify_paths(paths: Sequence[str] | None) -> PathScope:
    """Classify changed paths into affected modules and workflow jobs."""
    if paths is None:
        return FULL_PR_SCOPE

    test_mods: set[str] = set()
    lint_mods: set[str] = set()
    tmux_mods: set[str] = set()
    run_scripts = False
    run_generated = False
    run_api_diff = False
    run_windows = False
    run_fuzz = False

    for raw in paths:
        path = raw.strip().removeprefix("./")
        if not path:
            continue
        if path.startswith(".github/"):
            return FULL_PR_SCOPE
        if path in (".golangci.yml",):
            lint_mods.update(ALL_MODULES)
            continue
        if path in ("LICENSE", ".gitignore", ".editorconfig"):
            continue
        if path.endswith(".md") or path.startswith("docs/"):
            run_generated = True
            continue
        if path.startswith("scripts/"):
            run_scripts = True
            if path.startswith(SCRIPT_INFRA_PREFIXES):
                test_mods.update(ALL_MODULES)
                lint_mods.update(ALL_MODULES)
                tmux_mods.update(ALL_MODULES)
                run_generated = True
                run_api_diff = True
                run_windows = True
                run_fuzz = True
            elif path.startswith("scripts/fuzz-targets/"):
                run_fuzz = True
            elif path.startswith("scripts/api-diff/"):
                run_api_diff = True
            continue
        if path.startswith("mcp/"):
            test_mods.add("mcp")
            lint_mods.add("mcp")
            tmux_mods.add("mcp")
            run_generated = True
            run_api_diff = True
            continue
        if path.startswith("workspace/"):
            test_mods.add("workspace")
            lint_mods.add("workspace")
            tmux_mods.add("workspace")
            run_api_diff = True
            run_windows = True
            continue
        if path.startswith("examples/"):
            test_mods.add("examples")
            lint_mods.add("examples")
            tmux_mods.add("examples")
            run_generated = True
            continue
        if path.startswith("benchmarks/"):
            test_mods.add("benchmarks")
            lint_mods.add("benchmarks")
            continue
        if path.startswith("internal/tools/"):
            test_mods.add("internal/tools")
            lint_mods.add("internal/tools")
            continue
        # Core, shared workspace manifests, or any unrecognized root file fail safe to all Go modules.
        test_mods.update(ALL_MODULES)
        lint_mods.update(ALL_MODULES)
        tmux_mods.update(ALL_MODULES)
        run_generated = True
        run_api_diff = True
        run_windows = True
        run_fuzz = True

    return PathScope(
        test_modules=ordered_modules(test_mods),
        lint_modules=ordered_modules(lint_mods),
        tmux_modules=ordered_modules(tmux_mods),
        run_scripts=run_scripts,
        run_generated=run_generated,
        run_api_diff=run_api_diff,
        run_windows=run_windows,
        run_fuzz=run_fuzz,
    )


@dataclass
class Plan:
    """The matrices and job list one run needs."""

    scope: str
    lanes: list[dict[str, Any]]
    rejected: list[str]
    go_versions: list[str]
    os: str
    refs: list[str]
    root_release_tag: str
    test_groups: list[dict[str, object]]
    lint_modules: tuple[str, ...]
    tmux_modules: tuple[str, ...]
    run_scripts: bool
    run_generated: bool
    run_api_diff: bool
    run_lint: bool
    run_windows: bool
    run_fuzz: bool
    run_benchmarks: bool

    @property
    def jobs(self) -> int:
        return len(self.lanes) + len(self.rejected)

    @property
    def skip(self) -> str:
        skipped = []
        if not self.test_groups:
            skipped.append("test")
        if not self.run_scripts:
            skipped.append("scripts")
        if not self.run_generated:
            skipped.append("generated")
        if not self.run_api_diff:
            skipped.append("api-diff")
        if not self.run_lint:
            skipped.append("lint")
        if not self.run_windows:
            skipped.append("windows-resolver")
        if not self.run_fuzz:
            skipped.append("fuzz")
        if not self.run_benchmarks:
            skipped.append("benchmarks")
        if not self.lanes:
            skipped.append("tmux-matrix")
        if not self.rejected:
            skipped.append("tmux-rejected")
        return " ".join(skipped)


def make_plan(
    manifest: Manifest,
    event: str,
    ref: str,
    environ: Mapping[str, str],
) -> Plan:
    """Plan the lanes for one event.

    >>> manifest = parse_manifest("supported 3.3a\\nsupported 3.8\\ncontrol 3.7\\ngo 1.26\\n")
    >>> make_plan(manifest, "pull_request", "", {}).refs
    ['3.3a', '3.8']
    """
    dispatch = event == "workflow_dispatch"
    scope = "edges"
    match event:
        case "push":
            if ref.startswith("refs/tags/"):
                scope = "full"
        case "pull_request" | "merge_group":
            pass
        case "workflow_dispatch":
            scope = environ.get("INPUT_SCOPE") or "edges"
        case _:
            die(f"no plan for the {event} event")
    if scope not in ("edges", "full", "custom"):
        die(f"scope must be edges, full or custom, got: {scope}")

    path_scope = FULL_PR_SCOPE
    run_benchmarks = True
    if event == "pull_request":
        path_scope = classify_paths(read_changed_files(environ))
        run_benchmarks = False

    runner = "ubuntu-24.04-arm"
    tmate = "off"
    lane_go = ["stable"]
    tests_go = [manifest.go_versions[0]] if event == "pull_request" else list(manifest.go_versions)
    if dispatch:
        if requested := environ.get("INPUT_OS"):
            if requested not in RUNNERS:
                die(
                    "os must be ubuntu-latest, ubuntu-24.04, ubuntu-22.04 or ubuntu-24.04-arm, "
                    f"got: {requested}"
                )
            runner = requested
        tmate = environ.get("INPUT_TMATE") or "off"
        if tmate not in TMATE_MODES:
            die(f"tmate must be off, before-tests or on-failure, got: {tmate}")
        if (versions := environ.get("INPUT_GO_VERSION", "")).strip():
            tests_go = split_list(versions, "go-version")
            for toolchain in tests_go:
                if not valid_toolchain(toolchain):
                    die(f"go-version has an invalid item: {toolchain}")
            lane_go = list(tests_go)

    refs: list[str] = []
    rejected: list[str] = []
    match scope:
        case "edges":
            if path_scope.tmux_modules:
                refs = [manifest.supported[0]]
                if manifest.supported[-1] != manifest.supported[0]:
                    refs.append(manifest.supported[-1])
        case "full":
            refs = [*manifest.supported, *manifest.development]
            rejected = list(manifest.refused)
        case "custom":
            for item in split_list(environ.get("INPUT_TMUX_REF", ""), "tmux-ref"):
                if not valid_ref(item):
                    die(
                        "tmux-ref has an invalid item "
                        f"(want ^[A-Za-z0-9._/-]{{1,64}}$, no leading dash): {item}"
                    )
                (rejected if item in manifest.refused else refs).append(item)

    lanes: list[dict[str, Any]] = []
    for name in refs:
        if name in manifest.development:
            expect, advisory, has_control = "tmux next-*", True, True
        elif is_release(name):
            expect, advisory = f"tmux {name}", False
            has_control = release_key(manifest.control) <= release_key(name)
        else:
            expect, advisory, has_control = "tmux *", False, True
        label = name[:12] if COMMIT.fullmatch(name) else name
        for toolchain in lane_go:
            lane_label = label if toolchain == "stable" else f"{label}, go {toolchain}"
            lanes.append(
                {
                    "tmux-version": name,
                    "name": lane_label,
                    "go-version": toolchain,
                    "expect": expect,
                    "advisory": advisory,
                    "control": has_control,
                    "tmate": tmate,
                }
            )

    if tmate != "off" and (len(lanes) != 1 or rejected):
        die(
            f"tmate needs exactly one tmux lane and the plan has {len(lanes) + len(rejected)}; "
            "name one tmux-ref and at most one go-version"
        )
    root_release_tag = ""
    if ref.startswith("refs/tags/v"):
        tag = ref.removeprefix("refs/tags/")
        if "/" not in tag:
            root_release_tag = tag
    return Plan(
        scope=scope,
        lanes=lanes,
        rejected=rejected,
        go_versions=tests_go,
        os=runner,
        refs=refs,
        root_release_tag=root_release_tag,
        test_groups=build_test_groups(path_scope.test_modules),
        lint_modules=path_scope.lint_modules,
        tmux_modules=path_scope.tmux_modules,
        run_scripts=path_scope.run_scripts,
        run_generated=path_scope.run_generated,
        run_api_diff=path_scope.run_api_diff,
        run_lint=bool(path_scope.lint_modules),
        run_windows=path_scope.run_windows,
        run_fuzz=path_scope.run_fuzz,
        run_benchmarks=run_benchmarks,
    )


def compact(value: object) -> str:
    return json.dumps(value, separators=(",", ":"), ensure_ascii=False)


def flag(value: bool) -> str:
    return "true" if value else "false"


def render_outputs(plan: Plan) -> str:
    """Write the plan the way the workflow reads it from $GITHUB_OUTPUT."""
    return "".join(
        f"{key}={value}\n"
        for key, value in (
            ("scope", plan.scope),
            ("tmux", compact(plan.lanes)),
            ("rejected", compact(plan.rejected)),
            ("go-versions", compact(plan.go_versions)),
            ("os", plan.os),
            ("skip", plan.skip),
            ("jobs", plan.jobs),
            ("root-release-tag", plan.root_release_tag),
            ("test-groups", compact(plan.test_groups)),
            ("lint-modules", " ".join(plan.lint_modules)),
            ("tmux-modules", ",".join(plan.tmux_modules)),
            ("run-scripts", flag(plan.run_scripts)),
            ("run-generated", flag(plan.run_generated)),
            ("run-api-diff", flag(plan.run_api_diff)),
            ("run-lint", flag(plan.run_lint)),
            ("run-windows", flag(plan.run_windows)),
            ("run-fuzz", flag(plan.run_fuzz)),
            ("run-benchmarks", flag(plan.run_benchmarks)),
        )
    )


def render_summary(plan: Plan) -> str:
    return (
        "### tmux plan\n\n"
        f"- scope: `{plan.scope}`\n"
        f"- tmux lanes: `{' '.join(plan.refs)}`\n"
        f"- refused releases: `{' '.join(plan.rejected)}`\n"
        f"- Go: `{' '.join(plan.go_versions)}`\n"
        f"- planned tmux jobs: {plan.jobs}\n"
        f"- skipped jobs: `{plan.skip}`\n"
    )


def verify(needs_json: str, allow_skipped: str) -> list[str]:
    """List the jobs that did not pass, as `job: result`.

    A job the plan left out of scope may be skipped; every other job has to
    have succeeded.

    >>> verify('{"plan":{"result":"success"},"test":{"result":"failure"}}', "")
    ['test: failure']
    >>> verify('{"plan":{"result":"success"},"tmux-rejected":{"result":"skipped"}}', "tmux-rejected")
    []
    """
    try:
        needs = json.loads(needs_json)
        if not isinstance(needs, dict) or not needs:
            raise ValueError("no jobs to verify")
        results = {}
        for job, need in needs.items():
            if need is not None and not isinstance(need, dict):
                raise ValueError(f"{job} is not an object")
            results[job] = None if need is None else need.get("result")
    except ValueError:
        die("NEEDS_JSON holds no jobs")
    skippable = allow_skipped.split(" ")
    return [
        f"{job}: {'null' if result is None else result}"
        for job, result in results.items()
        if result != "success" and (result != "skipped" or job not in skippable)
    ]


def run(argv: Sequence[str], environ: Mapping[str, str]) -> int:
    try:
        if argv[:1] == ["verify"]:
            needs = environ.get("NEEDS_JSON", "")
            if not needs:
                die("verify needs NEEDS_JSON")
            if failures := verify(needs, environ.get("ALLOW_SKIPPED", "")):
                print(
                    "::error::required: these jobs did not pass:\n" + "\n".join(failures),
                    file=sys.stderr,
                )
                return 1
            print("required: every planned job passed")
            return 0
        if argv:
            die(f"unknown argument: {argv[0]}")

        if not (event := environ.get("GITHUB_EVENT_NAME")):
            die("GITHUB_EVENT_NAME is not set")
        manifest_path = Path(environ["CI_MATRIX"]) if "CI_MATRIX" in environ else MANIFEST
        if not manifest_path.is_file():
            die(f"no manifest at {manifest_path}")
        manifest = parse_manifest(manifest_path.read_text())
        plan = make_plan(manifest, event, environ.get("GITHUB_REF", ""), environ)
    except PlanError as error:
        print(f"::error::ci-plan: {error}", file=sys.stderr)
        return 1

    outputs = render_outputs(plan)
    if output := environ.get("GITHUB_OUTPUT"):
        with Path(output).open("a") as handle:
            handle.write(outputs)
    else:
        sys.stdout.write(outputs)
    if summary := environ.get("GITHUB_STEP_SUMMARY"):
        with Path(summary).open("a") as handle:
            handle.write(render_summary(plan))
    return 0


def main() -> int:
    return run(sys.argv[1:], os.environ)


if __name__ == "__main__":
    sys.exit(main())
