"""Governance status marker (T-54, C4): state, change-only writes, fail-open."""

from __future__ import annotations

import io
import json
import sys
import time
from contextlib import redirect_stderr
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))

import governance_status as gs  # noqa: E402


def _report(workspace: Path, status_file: Path, uploads: list, upload_ok: bool = True):
    err = io.StringIO()
    with redirect_stderr(err):
        payload = gs.report(
            workspace=workspace,
            status_file=status_file,
            runtime="deepseek-harness",
            worker="w1",
            remote="agentteams/agentteams-storage/agents/w1",
            upload=lambda remote, local, target: (uploads.append((remote, target)), upload_ok)[1],
        )
    return payload, err.getvalue()


def test_inspect_states(tmp_path: Path) -> None:
    ws = tmp_path / "ws"
    ws.mkdir()
    assert gs.inspect_governance(ws)["state"] == "absent"
    (ws / "AGENTS.md").write_text("a", encoding="utf-8")
    assert gs.inspect_governance(ws)["state"] == "partial"
    assert gs.inspect_governance(ws)["missing"] == ["SOUL.md"]
    (ws / "SOUL.md").write_text("s", encoding="utf-8")
    assert gs.inspect_governance(ws)["state"] == "present"
    # HEARTBEAT alone is not governance.
    ws2 = tmp_path / "ws2"
    ws2.mkdir()
    (ws2 / "HEARTBEAT.md").write_text("h", encoding="utf-8")
    assert gs.inspect_governance(ws2)["state"] == "partial"


def test_absent_writes_uploads_and_warns_once(tmp_path: Path) -> None:
    ws = tmp_path / "ws"
    ws.mkdir()
    status = tmp_path / "runtime" / "governance-status.json"
    uploads: list = []
    payload, err = _report(ws, status, uploads)
    assert payload["state"] == "absent"
    assert payload["marker"] == "governance_absent"
    assert err.count("governance_warning") == 1
    assert uploads == [("agentteams/agentteams-storage/agents/w1", "runtime/governance-status.json")]
    first_mtime = status.stat().st_mtime_ns
    # Steady state: same signature -> no write, no upload, no warning.
    payload2, err2 = _report(ws, status, uploads)
    assert payload2["state"] == "absent"
    assert err2 == ""
    assert len(uploads) == 1
    assert status.stat().st_mtime_ns == first_mtime
    # Transition absent -> present: rewrite + upload, and no warning.
    (ws / "AGENTS.md").write_text("a", encoding="utf-8")
    (ws / "SOUL.md").write_text("s", encoding="utf-8")
    payload3, err3 = _report(ws, status, uploads)
    assert payload3["state"] == "present"
    assert payload3["marker"] == ""
    assert err3 == ""
    assert len(uploads) == 2
    saved = json.loads(status.read_text(encoding="utf-8"))
    assert saved["state"] == "present"
    assert saved["checked_at"].endswith("Z")


def test_upload_failure_is_fail_open(tmp_path: Path) -> None:
    ws = tmp_path / "ws"
    ws.mkdir()
    status = tmp_path / "runtime" / "governance-status.json"
    payload, err = _report(ws, status, [], upload_ok=False)
    assert payload["state"] == "absent"
    assert payload["uploaded"] is False
    assert status.is_file()
    assert "governance_warning" in err


def test_partial_state_marker(tmp_path: Path) -> None:
    ws = tmp_path / "ws"
    ws.mkdir()
    (ws / "AGENTS.md").write_text("a", encoding="utf-8")
    status = tmp_path / "runtime" / "governance-status.json"
    payload, err = _report(ws, status, [])
    assert payload["state"] == "partial"
    assert payload["marker"] == "governance_absent"
    assert payload["missing"] == ["SOUL.md"]
    assert "state=partial" in err


def test_cli_is_silent_and_succeeds(tmp_path: Path) -> None:
    ws = tmp_path / "ws"
    ws.mkdir()
    (ws / "AGENTS.md").write_text("a", encoding="utf-8")
    (ws / "SOUL.md").write_text("s", encoding="utf-8")
    status = tmp_path / "runtime" / "governance-status.json"
    err = io.StringIO()
    with redirect_stderr(err):
        code = gs.main(
            [
                "--workspace",
                str(ws),
                "--status-file",
                str(status),
                "--runtime",
                "pi",
                "--worker",
                "w1",
                "--remote",
                "",
            ]
        )
    assert code == 0
    assert err.getvalue() == ""
    assert json.loads(status.read_text(encoding="utf-8"))["state"] == "present"
    # Unwritable/missing workspace still exits 0 (fail-open).
    with redirect_stderr(io.StringIO()):
        assert gs.main(
            [
                "--workspace",
                str(tmp_path / "missing"),
                "--status-file",
                str(tmp_path / "runtime2" / "governance-status.json"),
                "--runtime",
                "pi",
                "--worker",
                "w1",
            ]
        ) == 0
