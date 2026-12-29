# acceptance_gate: run the bundled Millforge R6 deterministic acceptance gate.
"""MCP tool ``acceptance_gate``: run the bundled Millforge R6 gate.

The gate sources are copied verbatim from the Millforge repository
(``tools/r6_acceptance_gate.py``, ``tools/r6_acceptance_gate_v2.py``,
``tools/r6_acceptance_gate_v2_2.py`` and
``tools/R6-ACCEPTANCE-GROUNDING.json``; see README.md next to this module
for the source commit and sha256 sums) and packaged inside the TeamHarness
plugin, so the tool is self-contained and needs no Millforge checkout.

Read-only contract: the bundled scripts are copied into a temporary
directory and executed there with ``sys.executable``; the gate writes its
report to a temporary JSON file; ``PYTHONDONTWRITEBYTECODE=1`` keeps the
gate's own imports from writing ``__pycache__`` into the task workspace.
The task workspace is only read.
"""
from __future__ import annotations

import json
import os
import shutil
import subprocess
import sys
import tempfile
import time
from pathlib import Path
from typing import Any

TOOL_NAME = "acceptance_gate"
DEFAULT_TASK = "R6-SW-02"
ALLOWED_TASKS = ("R6-SW-02", "R6-OPS-01")
GATE_SCHEMA_PREFIX = "millforge-r6-acceptance-gate/"
GATE_SCRIPT = "r6_acceptance_gate_v2_2.py"
GATE_FILES = (
    "r6_acceptance_gate.py",
    "r6_acceptance_gate_v2.py",
    "r6_acceptance_gate_v2_2.py",
    "R6-ACCEPTANCE-GROUNDING.json",
)
GATE_TIMEOUT_SECONDS = 120
STDERR_TAIL_CHARS = 2000
STDOUT_TAIL_CHARS = 2000
ALLOWED_ARGUMENTS = frozenset({"task", "workspace"})
# Explicit workspace, then runtime task-workspace env, then workspace env,
# then the process current directory.
WORKSPACE_ENV_KEYS = ("AGENTTEAMS_TASK_WORKSPACE", "AGENTTEAMS_WORKSPACE")
BUNDLE_DIR = Path(__file__).resolve().parent


def _elapsed_ms(started: float) -> int:
    return max(0, int(round((time.monotonic() - started) * 1000)))


def _as_text(value: Any) -> str:
    if value is None:
        return ""
    if isinstance(value, bytes):
        return value.decode("utf-8", errors="replace")
    return str(value)


def _tail(value: Any, limit: int) -> str:
    text = _as_text(value).strip()
    if len(text) <= limit:
        return text
    return text[-limit:]


def _failure(
    error: str,
    message: str,
    *,
    task_id: str | None = None,
    workspace: Path | str | None = None,
    stderr: Any = "",
    stdout: Any = "",
    exit_code: int | None = None,
    duration_ms: int = 0,
    extra: dict[str, Any] | None = None,
) -> dict[str, Any]:
    payload: dict[str, Any] = {
        "ok": False,
        "tool": TOOL_NAME,
        "task_id": task_id,
        "workspace": str(workspace) if workspace is not None else None,
        "error": error,
        "message": message,
        "stderr": _tail(stderr, STDERR_TAIL_CHARS),
        "duration_ms": duration_ms,
    }
    if exit_code is not None:
        payload["exit_code"] = exit_code
    stdout_tail = _tail(stdout, STDOUT_TAIL_CHARS)
    if stdout_tail:
        payload["stdout"] = stdout_tail
    if extra:
        payload.update(extra)
    return payload


def _parse_task(arguments: dict[str, Any], started: float) -> tuple[str | None, dict[str, Any] | None]:
    raw = arguments.get("task")
    if raw is None or raw == "":
        return DEFAULT_TASK, None
    if not isinstance(raw, str):
        return None, _failure(
            "invalid_task",
            f"task must be one of: {', '.join(ALLOWED_TASKS)}",
            duration_ms=_elapsed_ms(started),
        )
    task = raw.strip()
    if task not in ALLOWED_TASKS:
        return None, _failure(
            "invalid_task",
            f"task must be one of: {', '.join(ALLOWED_TASKS)}; got {raw!r}",
            duration_ms=_elapsed_ms(started),
        )
    return task, None


def _parse_workspace(arguments: dict[str, Any], started: float) -> tuple[Path | None, dict[str, Any] | None]:
    raw = arguments.get("workspace")
    if isinstance(raw, str):
        raw = raw.strip() or None
    elif raw is not None:
        return None, _failure(
            "invalid_workspace",
            "workspace must be a string directory path",
            duration_ms=_elapsed_ms(started),
        )
    if raw is None:
        for key in WORKSPACE_ENV_KEYS:
            value = os.getenv(key, "").strip()
            if value:
                raw = value
                break
    if raw is None:
        try:
            raw = os.getcwd()
        except OSError as exc:
            return None, _failure(
                "invalid_workspace",
                f"could not resolve the current directory as workspace: {exc}",
                duration_ms=_elapsed_ms(started),
            )
    try:
        path = Path(raw).expanduser().resolve()
    except (OSError, RuntimeError, ValueError) as exc:
        return None, _failure(
            "invalid_workspace",
            f"workspace path is invalid: {exc}",
            duration_ms=_elapsed_ms(started),
        )
    if not path.exists():
        return None, _failure(
            "workspace_not_found",
            f"workspace directory does not exist: {path}",
            workspace=path,
            duration_ms=_elapsed_ms(started),
        )
    if not path.is_dir():
        return None, _failure(
            "invalid_workspace",
            f"workspace path is not a directory: {path}",
            workspace=path,
            duration_ms=_elapsed_ms(started),
        )
    return path, None


def _validate_report(report: Any) -> str | None:
    if not isinstance(report, dict):
        return "report is not a JSON object"
    verdict = report.get("verdict")
    if verdict not in ("PASS", "REJECT"):
        return f"unexpected verdict {verdict!r}"
    schema = report.get("schema")
    if not isinstance(schema, str) or not schema.startswith(GATE_SCHEMA_PREFIX):
        return f"unexpected gate schema {schema!r}"
    if not isinstance(report.get("checks"), list):
        return "checks is not a list"
    return None


def _compact_check(check: dict[str, Any]) -> dict[str, Any]:
    return {
        "id": check.get("id"),
        "status": check.get("status"),
        "blocking": bool(check.get("blocking", True)),
        "expected": check.get("expected"),
        "observed": check.get("observed"),
        "hint": check.get("hint"),
        "provenance": check.get("provenance"),
    }


def _compact_report(
    report: dict[str, Any],
    *,
    task: str,
    workspace: Path,
    duration_ms: int,
) -> dict[str, Any]:
    checks = [check for check in report.get("checks", []) if isinstance(check, dict)]
    failed = [check for check in checks if check.get("status") == "FAIL"]
    skipped = sum(1 for check in checks if check.get("status") == "SKIP")
    failed_ids = report.get("failed_ids")
    if not isinstance(failed_ids, list):
        failed_ids = [check.get("id") for check in failed]
    checks_total = report.get("checks_total")
    if not isinstance(checks_total, int) or isinstance(checks_total, bool):
        checks_total = len(checks)
    checks_failed = report.get("checks_failed")
    if not isinstance(checks_failed, int) or isinstance(checks_failed, bool):
        checks_failed = len(failed)
    blocking_failed = report.get("blocking_failed")
    if not isinstance(blocking_failed, int) or isinstance(blocking_failed, bool):
        blocking_failed = sum(1 for check in failed if bool(check.get("blocking", True)))
    schema = str(report.get("schema"))
    gate_version = schema.rsplit("/", 1)[-1] if "/" in schema else schema
    return {
        "ok": True,
        "tool": TOOL_NAME,
        "task_id": str(report.get("task_id") or task),
        "workspace": str(workspace),
        "verdict": report.get("verdict"),
        "checks_total": checks_total,
        "checks_failed": checks_failed,
        "blocking_failed": blocking_failed,
        "checks_skipped": skipped,
        "failed_ids": [str(item) for item in failed_ids],
        "failed": [_compact_check(check) for check in failed],
        "schema": schema,
        "gate_version": gate_version,
        "duration_ms": duration_ms,
    }


def acceptance_gate(arguments: dict[str, Any]) -> dict[str, Any]:
    """Run the bundled Millforge R6 acceptance gate for one task workspace.

    Returns a compact report: the blocking verdict plus only the failed
    checks (id, status, blocking, expected, observed, hint, provenance).
    Tool and argument errors return ok=false with an error code and the
    stderr tail; the server maps ok=false to the MCP isError flag.
    """
    started = time.monotonic()
    if not isinstance(arguments, dict):
        return _failure("invalid_arguments", "arguments must be a JSON object", duration_ms=_elapsed_ms(started))
    unknown = sorted(str(key) for key in arguments if key not in ALLOWED_ARGUMENTS)
    if unknown:
        return _failure(
            "invalid_arguments",
            f"unsupported arguments: {', '.join(unknown)}; supported: {', '.join(sorted(ALLOWED_ARGUMENTS))}",
            duration_ms=_elapsed_ms(started),
        )
    task, error = _parse_task(arguments, started)
    if error is not None:
        return error
    assert task is not None
    workspace, error = _parse_workspace(arguments, started)
    if error is not None:
        return error
    assert workspace is not None
    missing = [name for name in GATE_FILES if not (BUNDLE_DIR / name).is_file()]
    if missing:
        return _failure(
            "gate_bundle_incomplete",
            f"bundled acceptance gate files are missing: {', '.join(missing)}",
            task_id=task,
            workspace=workspace,
            duration_ms=_elapsed_ms(started),
        )
    with tempfile.TemporaryDirectory(prefix="teamharness-acceptance-gate-") as tmp:
        temp_dir = Path(tmp)
        for name in GATE_FILES:
            shutil.copyfile(BUNDLE_DIR / name, temp_dir / name)
        script = temp_dir / GATE_SCRIPT
        json_out = temp_dir / "gate.json"
        command = [
            sys.executable or "python3",
            str(script),
            "--task", task,
            "--workspace", str(workspace),
            "--json-out", str(json_out),
        ]
        env = dict(os.environ)
        env["PYTHONDONTWRITEBYTECODE"] = "1"
        try:
            completed = subprocess.run(
                command,
                capture_output=True,
                text=True,
                timeout=GATE_TIMEOUT_SECONDS,
                cwd=str(temp_dir),
                env=env,
                check=False,
            )
        except subprocess.TimeoutExpired as exc:
            return _failure(
                "gate_timeout",
                f"bundled acceptance gate exceeded the {GATE_TIMEOUT_SECONDS}s timeout",
                task_id=task,
                workspace=workspace,
                stderr=exc.stderr,
                stdout=exc.stdout,
                duration_ms=_elapsed_ms(started),
                extra={"timeout_ms": int(GATE_TIMEOUT_SECONDS * 1000)},
            )
        except OSError as exc:
            return _failure(
                "gate_launch_failed",
                f"could not start the bundled acceptance gate: {exc}",
                task_id=task,
                workspace=workspace,
                duration_ms=_elapsed_ms(started),
            )
        duration_ms = _elapsed_ms(started)
        exit_code = completed.returncode
        stderr = completed.stderr
        stdout = completed.stdout
        if exit_code not in (0, 1):
            return _failure(
                "gate_failed",
                f"bundled acceptance gate exited with code {exit_code}",
                task_id=task,
                workspace=workspace,
                stderr=stderr,
                stdout=stdout,
                exit_code=exit_code,
                duration_ms=duration_ms,
            )
        try:
            report = json.loads(json_out.read_text(encoding="utf-8"))
        except (OSError, ValueError) as exc:
            return _failure(
                "gate_invalid_output",
                f"bundled acceptance gate did not produce a readable JSON report: {exc}",
                task_id=task,
                workspace=workspace,
                stderr=stderr,
                stdout=stdout,
                exit_code=exit_code,
                duration_ms=duration_ms,
            )
        invalid = _validate_report(report)
        if invalid is not None:
            return _failure(
                "gate_invalid_output",
                f"bundled acceptance gate report is invalid: {invalid}",
                task_id=task,
                workspace=workspace,
                stderr=stderr,
                stdout=stdout,
                exit_code=exit_code,
                duration_ms=duration_ms,
            )
        return _compact_report(report, task=task, workspace=workspace, duration_ms=duration_ms)
