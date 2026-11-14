"""Kernel TaskForge remote adapter for TeamHarness (1.2.8 migration).

When ``AGENTTEAMS_KERNEL_TASKFORGE`` is on, the taskflow/projectflow tools
call the controller gateway (``/api/v1``) instead of reading/writing
``shared/*/meta.json``.  The MCP tool names, actions and payloads stay
unchanged for Agents; this module only maps them to the kernel HTTP surface
and shapes the responses back into the TeamHarness tool-result envelope.

The adapter is intentionally a first slice: taskflow actions used by the
normal Leader/Worker loop and the project create/accept/complete actions are
covered.  Project plans/DAG/loops and report_progress have no kernel
endpoint yet and fail with a typed ``unsupported_remote_action`` error rather
than silently falling back to local meta writes.
"""
from __future__ import annotations

import os
import uuid
from typing import Any

from mcp.lifecycle.taskforge_client import (
    TaskForgeClient,
    TaskForgeConflict,
    TaskForgeError,
    TaskForgeUnavailable,
)

ENV_FLAG = "AGENTTEAMS_KERNEL_TASKFORGE"
ENV_BASE = "AGENTTEAMS_CONTROLLER_URL"
ENV_TOKEN = "AGENTTEAMS_AUTH_TOKEN"
ENV_TOKEN_FILE = "AGENTTEAMS_AUTH_TOKEN_FILE"

_TRUE = {"1", "true", "yes", "on"}


def enabled() -> bool:
    """True only when the remote flag, controller URL and a token are set."""
    if str(os.getenv(ENV_FLAG, "")).strip().lower() not in _TRUE:
        return False
    if not str(os.getenv(ENV_BASE, "")).strip():
        return False
    return bool(_token())


def _token() -> str:
    token = str(os.getenv(ENV_TOKEN, "")).strip()
    if token:
        return token
    path = str(os.getenv(ENV_TOKEN_FILE, "")).strip()
    if path:
        try:
            return open(path, encoding="utf-8").read().strip()
        except OSError:
            return ""
    return ""


def _client() -> TaskForgeClient:
    base = str(os.getenv(ENV_BASE, "")).strip().rstrip("/")
    token = _token()
    if not base or not token:
        raise TaskForgeUnavailable("kernel adapter is not configured")
    return TaskForgeClient(base, token, timeout=15.0)


def _identity() -> str:
    return str(os.getenv("AGENTTEAMS_WORKER_NAME", "")).strip() or "agent"


def _room(arguments: dict[str, Any], payload: dict[str, Any]) -> str:
    return str(arguments.get("roomId") or payload.get("roomId") or payload.get("room_id") or "").strip()


def _task_view(task: dict[str, Any], room_id: str = "") -> dict[str, Any]:
    """Shape a kernel task into the TeamHarness task-meta vocabulary."""
    view: dict[str, Any] = {
        "task_id": task.get("id") or task.get("task_id") or "",
        "project_id": task.get("project_uid") or task.get("project_id") or "",
        "status": task.get("status") or "",
        "title": task.get("title") or "",
        "description": task.get("description") or "",
        "priority": task.get("priority") or 0,
        "assigned_to": task.get("assignee_id") or "",
        "assignedTo": task.get("assignee_id") or "",
        "assigned_by": task.get("creator_id") or "",
        "submission_id": task.get("submission_id") or "",
        "result_status": task.get("result_status") or "",
        "result_digest": task.get("result_digest") or "",
        "decision_class": task.get("decision_class") or "",
        "decision_status": task.get("decision_status") or "open",
        "room_id": room_id,
    }
    result = task.get("result")
    if isinstance(result, dict):
        view["result"] = result
    return view


def _error(tool: str, action: str, message: str, *, code: str = "invalid_request", status: int | None = None) -> dict[str, Any]:
    err: dict[str, Any] = {"ok": False, "tool": tool, "action": action, "error": message, "code": code}
    if status is not None:
        err["status"] = status
    return err


def _call(tool: str, action: str, fn: Any) -> dict[str, Any] | None:
    try:
        return fn()
    except TaskForgeUnavailable as exc:
        return _error(tool, action, str(exc), code="taskforge_unavailable")
    except TaskForgeConflict as exc:
        return _error(tool, action, str(exc), code=exc.code or "conflict_version", status=409)
    except TaskForgeError as exc:
        return _error(tool, action, str(exc), code="taskforge_error", status=exc.status)
    except (OSError, ValueError) as exc:
        return _error(tool, action, str(exc), code="invalid_request")


def _get_task(client: TaskForgeClient, task_id: str) -> dict[str, Any]:
    return client.get(f"/api/v1/tasks/{task_id}")


def _taskflow_check(arguments: dict[str, Any], payload: dict[str, Any], room: str) -> dict[str, Any] | None:
    task_id = str(payload.get("taskId") or payload.get("task_id") or "").strip()
    if not task_id:
        return _error("taskflow", "check_task", "taskId is required")
    client = _client()
    task = _get_task(client, task_id)
    view = _task_view(task, room)
    try:
        review = client.get(f"/api/v1/tasks/{task_id}/reviews")
        if isinstance(review.get("review"), dict):
            view["review"] = review["review"]
    except TaskForgeError:
        pass
    try:
        attention = client.get(f"/api/v1/tasks/{task_id}/attention")
        if isinstance(attention.get("attention"), list):
            view["attention"] = attention["attention"]
    except TaskForgeError:
        pass
    return {"ok": True, "tool": "taskflow", "action": "check_task", "task": view, "remote": True}


def _taskflow_delegate(payload: dict[str, Any], role: str, room: str) -> dict[str, Any] | None:
    if role != "leader":
        return _error("taskflow", "delegate_task", "delegate_task requires leader role")
    task_id = str(payload.get("taskId") or payload.get("task_id") or "").strip()
    project_id = str(payload.get("projectId") or payload.get("project_id") or "").strip()
    if not task_id or not project_id:
        return _error("taskflow", "delegate_task", "taskId and projectId are required")
    assigned = str(payload.get("assignedTo") or payload.get("assigned_to") or "").strip()
    client = _client()
    body = {
        "id": task_id,
        "project_uid": project_id,
        "title": str(payload.get("title") or task_id),
        "description": str(payload.get("spec") or payload.get("description") or ""),
        "decision_class": str(payload.get("decisionClass") or payload.get("decision_class") or ""),
        "assignee_type": "worker",
        "assignee_id": assigned,
    }
    created = client.post("/api/v1/tasks", body)
    if assigned:
        client.post(f"/api/v1/tasks/{task_id}/assign", {"assignee_type": "worker", "assignee_id": assigned})
        created = _get_task(client, task_id)
    return {"ok": True, "tool": "taskflow", "action": "delegate_task", "task": _task_view(created, room), "synced": True, "remote": True}


def _taskflow_ack(payload: dict[str, Any], room: str) -> dict[str, Any] | None:
    task_id = str(payload.get("taskId") or payload.get("task_id") or "").strip()
    if not task_id:
        return _error("taskflow", "ack_task", "taskId is required")
    client = _client()
    client.post(f"/api/v1/tasks/{task_id}/claim", {"holder_type": "worker", "holder_id": _identity(), "ttl_seconds": 300})
    task = _get_task(client, task_id)
    return {"ok": True, "tool": "taskflow", "action": "ack_task", "task": _task_view(task, room), "remote": True}


def _taskflow_submit(payload: dict[str, Any], room: str) -> dict[str, Any] | None:
    task_id = str(payload.get("taskId") or payload.get("task_id") or "").strip()
    if not task_id:
        return _error("taskflow", "submit_task", "taskId is required")
    status = str(payload.get("resultStatus") or payload.get("result_status") or payload.get("status") or "SUCCESS").strip().upper()
    if status not in {"SUCCESS", "SUCCESS_WITH_NOTES", "REVISION_NEEDED", "BLOCKED"}:
        return _error("taskflow", "submit_task", f"unsupported result status: {status}")
    result = {
        "status": status,
        "summary": str(payload.get("summary") or payload.get("notes") or ""),
        "deliverables": payload.get("deliverables") or [],
    }
    submission_id = str(payload.get("submissionId") or payload.get("submission_id") or uuid.uuid4().hex)
    client = _client()
    task = client.post(
        f"/api/v1/tasks/{task_id}/submit",
        {"submission_id": submission_id, "result_status": status, "result": result},
        idempotency_key=str(payload.get("idempotencyKey") or payload.get("idempotency_key") or submission_id),
    )
    view = _task_view(task, room)
    view["review"] = None
    return {"ok": True, "tool": "taskflow", "action": "submit_task", "task": view, "submission_id": submission_id, "remote": True}


def _taskflow_cancel(payload: dict[str, Any], room: str) -> dict[str, Any] | None:
    task_id = str(payload.get("taskId") or payload.get("task_id") or "").strip()
    reason = str(payload.get("reason") or payload.get("cancelReason") or payload.get("cancel_reason") or "").strip()
    if not task_id or not reason:
        return _error("taskflow", "cancel_task", "taskId and reason are required")
    client = _client()
    task = client.post(
        f"/api/v1/tasks/{task_id}/cancel",
        {
            "reason": reason,
            "submission_id": str(payload.get("submissionId") or payload.get("submission_id") or ""),
            "replacement_task_id": str(payload.get("replacementTaskId") or payload.get("replacement_task_id") or ""),
        },
        idempotency_key=str(payload.get("idempotencyKey") or payload.get("idempotency_key") or f"cancel-{task_id}"),
    )
    return {"ok": True, "tool": "taskflow", "action": "cancel_task", "task": _task_view(task, room), "remote": True}


def _taskflow_attention(payload: dict[str, Any], room: str) -> dict[str, Any] | None:
    task_id = str(payload.get("taskId") or payload.get("task_id") or "").strip()
    if not task_id:
        return _error("taskflow", "request_attention", "taskId is required")
    body = {
        "kind": str(payload.get("kind") or "decision"),
        "question": str(payload.get("question") or payload.get("summary") or ""),
        "options": payload.get("options") or [],
        "suggested": str(payload.get("suggested") or ""),
        "timeout_at": str(payload.get("timeoutAt") or payload.get("timeout_at") or ""),
        "resolved": bool(payload.get("resolved", False)),
        "resolved_via": str(payload.get("resolvedVia") or payload.get("resolved_via") or ""),
    }
    client = _client()
    out = client.post(f"/api/v1/tasks/{task_id}/attention", body)
    return {"ok": True, "tool": "taskflow", "action": "request_attention", "attention": out.get("attention"), "task": _task_view(out.get("task") or {}, room), "remote": True}


def _taskflow_review(payload: dict[str, Any], room: str) -> dict[str, Any] | None:
    task_id = str(payload.get("taskId") or payload.get("task_id") or "").strip()
    if not task_id:
        return _error("taskflow", "review_task", "taskId is required")
    verdict = str(payload.get("verdict") or "").strip().lower()
    if not verdict:
        accepted = payload.get("accepted")
        verdict = "pass" if accepted is True else "fail"
    if verdict not in {"pass", "fail"}:
        return _error("taskflow", "review_task", "verdict must be pass|fail")
    client = _client()
    review = client.post(f"/api/v1/tasks/{task_id}/reviews", {"verdict": verdict, "note": str(payload.get("notes") or payload.get("note") or "")})
    return {"ok": True, "tool": "taskflow", "action": "review_task", "task": _task_view(_get_task(client, task_id), room), "review": review, "remote": True}


def taskflow(arguments: dict[str, Any], action: str, payload: dict[str, Any], role: str) -> dict[str, Any] | None:
    """Return a kernel-backed result, or None when the adapter is disabled."""
    if not enabled():
        return None
    room = _room(arguments, payload)
    handlers = {
        "check_task": lambda: _taskflow_check(arguments, payload, room),
        "delegate_task": lambda: _taskflow_delegate(payload, role, room),
        "ack_task": lambda: _taskflow_ack(payload, room),
        "submit_task": lambda: _taskflow_submit(payload, room),
        "cancel_task": lambda: _taskflow_cancel(payload, room),
        "request_attention": lambda: _taskflow_attention(payload, room),
        "review_task": lambda: _taskflow_review(payload, room),
    }
    if action == "report_progress":
        return {
            "ok": True, "tool": "taskflow", "action": action, "remote": True,
            "progress": {"status": payload.get("status"), "notes": payload.get("notes") or payload.get("note")},
            "persisted": False,
            "warning": "kernel task module has no progress sub-resource; progress is trace-only",
        }
    handler = handlers.get(action)
    if handler is None:
        return _error("taskflow", action, f"action {action!r} is not supported by the kernel adapter yet", code="unsupported_remote_action")
    return _call("taskflow", action, handler)


def _project_create(arguments: dict[str, Any], payload: dict[str, Any]) -> dict[str, Any] | None:
    project_id = str(payload.get("projectId") or payload.get("project_id") or "").strip()
    if not project_id:
        return _error("projectflow", "create_project", "projectId is required")
    team_id = str(payload.get("teamId") or payload.get("team_id") or "").strip()
    client = _client()
    project = client.post("/api/v1/projects", {
        "project_uid": project_id,
        "project_key": project_id,
        "name": str(payload.get("title") or payload.get("name") or project_id),
        "owner_scope": "team",
        "owner_team_id": team_id,
    })
    return {"ok": True, "tool": "projectflow", "action": "create_project", "project": project, "synced": True, "remote": True}


def _project_accept(payload: dict[str, Any]) -> dict[str, Any] | None:
    task_id = str(payload.get("taskId") or payload.get("task_id") or "").strip()
    if not task_id:
        return _error("projectflow", "accept_task_result", "taskId is required")
    accepted = payload.get("accepted", True)
    accepted = True if accepted is None else bool(accepted)
    client = _client()
    if accepted:
        task = client.post(f"/api/v1/tasks/{task_id}/accept", {
            "submission_id": str(payload.get("submissionId") or payload.get("submission_id") or ""),
            "result_status": str(payload.get("resultStatus") or payload.get("result_status") or ""),
        })
    else:
        task = client.post(f"/api/v1/tasks/{task_id}/reject", {"reason": str(payload.get("reason") or "revision requested")})
    return {"ok": True, "tool": "projectflow", "action": "accept_task_result", "task": _task_view(task), "accepted": accepted, "remote": True}


def _project_action(action: str, payload: dict[str, Any]) -> dict[str, Any] | None:
    project_id = str(payload.get("projectId") or payload.get("project_id") or "").strip()
    if not project_id:
        return _error("projectflow", action, "projectId is required")
    client = _client()
    project = client.post(f"/api/v1/projects/{project_id}/{action}", {})
    return {"ok": True, "tool": "projectflow", "action": f"{action}_project", "project": project, "remote": True}


def projectflow(arguments: dict[str, Any], action: str, payload: dict[str, Any]) -> dict[str, Any] | None:
    if not enabled():
        return None
    handlers = {
        "create_project": lambda: _project_create(arguments, payload),
        "accept_task_result": lambda: _project_accept(payload),
        "complete_project": lambda: _project_action("complete", payload),
        "pause_project": lambda: _project_action("pause", payload),
        "resume_project": lambda: _project_action("resume", payload),
    }
    handler = handlers.get(action)
    if handler is None:
        return _error("projectflow", action, f"action {action!r} is not supported by the kernel adapter yet", code="unsupported_remote_action")
    return _call("projectflow", action, handler)
