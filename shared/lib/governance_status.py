"""Report governance-file presence for a harness workspace (T-54, C4).

DSH and Pi pull ``SOUL.md`` / ``AGENTS.md`` / ``HEARTBEAT.md`` from object
storage each sync tick and stay fail-open when the controller has not written
them. Silence made that state invisible, so a worker could run without any
governance prompt and nobody could tell. This helper records the observed state
in ``<worker home>/runtime/governance-status.json``, mirrors it to
``agents/<worker>/runtime/governance-status.json`` and prints one stderr
warning per state transition; it never blocks startup or the sync loop.

Cost: three ``stat`` calls per tick. The status file is written and uploaded
only when the state (present / partial / absent) or the missing-file list
changes, so steady-state cost is one small read and no writes.
"""

from __future__ import annotations

import argparse
import json
import os
import subprocess
import sys
import tempfile
import time
from pathlib import Path
from typing import Callable, Iterable

# Match the TeamHarness governance vocabulary (policy_effects.GOVERNANCE_FILES):
# the two prompt files are required for a worker to be governed; HEARTBEAT is
# optional (many workers legitimately have none).
REQUIRED_FILES = ("SOUL.md", "AGENTS.md")
OPTIONAL_FILES = ("HEARTBEAT.md",)
MARKER = "governance_absent"


def inspect_governance(workspace: Path) -> dict:
    """Return the governance state of one workspace (read-only)."""
    present = [name for name in REQUIRED_FILES if (workspace / name).is_file()]
    missing = [name for name in REQUIRED_FILES if name not in present]
    optional_present = [name for name in OPTIONAL_FILES if (workspace / name).is_file()]
    if not missing:
        state = "present"
    elif present or optional_present:
        state = "partial"
    else:
        state = "absent"
    return {
        "state": state,
        "present": present,
        "missing": missing,
        "optional_present": optional_present,
    }


def _signature(state: dict) -> tuple:
    return (state["state"], tuple(state["missing"]))


def _write_status(path: Path, payload: dict) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, tmp = tempfile.mkstemp(prefix=".governance-status.", suffix=".tmp", dir=str(path.parent))
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as handle:
            json.dump(payload, handle, ensure_ascii=False, indent=1, sort_keys=True)
            handle.write("\n")
        os.replace(tmp, path)
    except BaseException:
        try:
            os.unlink(tmp)
        except OSError:
            pass
        raise


def upload_status(remote: str, local_path: Path, target: str) -> bool:
    """Copy the status object to object storage; best-effort, never raises."""
    if not remote:
        return False
    command = ["mc", "pipe", f"{remote.rstrip('/')}/{target}"]
    try:
        with open(local_path, "rb") as source:
            done = subprocess.run(
                command,
                stdin=source,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
                timeout=10,
            )
        return done.returncode == 0
    except Exception:
        return False


def report(
    *,
    workspace: Path,
    status_file: Path,
    runtime: str,
    worker: str,
    remote: str = "",
    upload: Callable[[str, Path, str], bool] = upload_status,
    now: Callable[[], float] = time.time,
) -> dict:
    """Inspect, and on a state change persist + mirror + warn (fail-open)."""
    state = inspect_governance(workspace)
    try:
        previous = json.loads(status_file.read_text(encoding="utf-8"))
    except Exception:
        previous = None
    changed = previous is None or _signature(previous) != _signature(state)
    payload = {
        "version": 1,
        "runtime": runtime,
        "worker": worker,
        "state": state["state"],
        "marker": MARKER if state["state"] != "present" else "",
        "present": state["present"],
        "missing": state["missing"],
        "optional_present": state["optional_present"],
        "checked_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(now())),
    }
    if changed:
        try:
            _write_status(status_file, payload)
        except Exception:
            pass
        try:
            uploaded = bool(upload(remote, status_file, "runtime/governance-status.json"))
        except Exception:
            uploaded = False
        payload["uploaded"] = uploaded
        if state["state"] != "present":
            sys.stderr.write(
                "governance_warning runtime=%s worker=%s state=%s marker=%s missing=%s\n"
                % (runtime, worker, state["state"], MARKER, ",".join(state["missing"]) or "-")
            )
            sys.stderr.flush()
    return payload


def main(argv: Iterable[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--workspace", required=True, type=Path)
    parser.add_argument("--status-file", required=True, type=Path)
    parser.add_argument("--runtime", required=True)
    parser.add_argument("--worker", required=True)
    parser.add_argument("--remote", default="")
    args = parser.parse_args(list(argv) if argv is not None else None)
    try:
        report(
            workspace=args.workspace,
            status_file=args.status_file,
            runtime=args.runtime,
            worker=args.worker,
            remote=args.remote,
        )
    except Exception:
        # Fail-open: a status report must never take the worker down.
        pass
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
