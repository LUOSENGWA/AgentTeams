# -*- coding: utf-8 -*-
"""Deferred task-artifact registration (T-56 / file-plane §8).

Storage-ref registration must happen only after the shared-storage
sync has placed the bytes in the bucket. `_publish_task_artifacts`
with defer_registration=True stashes a pending registration instead
of registering inline; `_register_deferred_task_artifacts` runs it
after `_sync_task` succeeds.
"""

from __future__ import annotations

import sys
from pathlib import Path

MCP_DIR = Path(__file__).resolve().parents[2] / "teamharness" / "mcp"
if str(MCP_DIR) not in sys.path:
    sys.path.insert(0, str(MCP_DIR))

import server  # noqa: E402,F401
from mcp.artifact import publish  # noqa: E402



def _published(pending: dict | None, status: str = "published") -> dict:
    result = {"status": status, "filename": "result.md"}
    if pending is not None:
        result["_pending_registration"] = pending
    return result


def _pending(path: str = "/ws/shared/tasks/t1/result.md") -> dict:
    return {
        "normalized": "shared/tasks/t1/result.md",
        "path": path,
        "filename": "result.md",
        "size": 42,
        "content_type": "text/markdown",
    }


def test_deferred_registration_runs_only_for_published_with_pending(monkeypatch):
    calls = []

    def fake_register(arguments, *, task_id, normalized, path, filename, size, content_type):
        calls.append((task_id, normalized, path, filename, size, content_type))
        return {"registered": True, "artifact_id": "art-1"}

    monkeypatch.setattr(publish, "_task_artifact_registration", fake_register)
    artifacts = [
        _published(_pending()),
        _published(None, status="failed"),
        _published(_pending("/ws/shared/tasks/t1/other.md"), status="skipped"),
        {"status": "published"},
    ]
    publish._register_deferred_task_artifacts({}, "t1", artifacts)

    assert calls == [
        ("t1", "shared/tasks/t1/result.md", Path("/ws/shared/tasks/t1/result.md"),
         "result.md", 42, "text/markdown")
    ]
    assert artifacts[0]["registered"] is True
    assert artifacts[0]["artifact_id"] == "art-1"
    assert "_pending_registration" not in artifacts[0]
    assert "_pending_registration" not in artifacts[2]


def test_deferred_registration_failure_degrades_without_raising(monkeypatch):
    # _task_artifact_registration is best-effort by contract: a failed
    # registration returns an error dict instead of raising, and the
    # deferred helper must merge it without propagating.
    def fake_register(*args, **kwargs):
        return {"registered": False, "registrationError": "service unavailable"}

    monkeypatch.setattr(publish, "_task_artifact_registration", fake_register)
    artifacts = [_published(_pending())]
    publish._register_deferred_task_artifacts({}, "t1", artifacts)
    assert artifacts[0]["registered"] is False
    assert artifacts[0]["registrationError"] == "service unavailable"
    assert "_pending_registration" not in artifacts[0]
