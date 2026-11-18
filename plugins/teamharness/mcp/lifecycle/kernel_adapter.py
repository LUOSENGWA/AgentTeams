"""Kernel TaskForge remote adapter for TeamHarness (1.2.8 migration).

When ``AGENTTEAMS_KERNEL_TASKFORGE`` is on, the taskflow/projectflow tools
call the controller gateway (``/api/v1``) instead of reading/writing
``shared/*/meta.json``.  The MCP tool names, actions and payloads stay
unchanged for Agents; this module only maps them to the kernel HTTP surface
and shapes the responses back into the TeamHarness tool-result envelope.

The adapter covers the taskflow actions used by the normal Leader/Worker
loop, the project create/accept/complete/pause/resume actions, and a
degraded ``plan_dag`` / ``ready_nodes`` pair: the kernel task module has no
plan or dependency-graph endpoint, so the DAG structure is validated and
evaluated locally from the plan the agent supplies while per-task state is
reconciled with (and overlaid from) the kernel.  Project loops and
report_progress still have no kernel mapping and fail with a typed
``unsupported_remote_action`` error rather than silently falling back to
local meta writes.
"""
from __future__ import annotations

import os
import uuid
from typing import Any

from mcp.common.config import _protocol_enforce_enabled
from mcp.lifecycle.review import ProtocolGuardError, _guard_delegate_decision_class
from mcp.lifecycle.taskforge_client import (
    TaskForgeClient,
    TaskForgeConflict,
    TaskForgeError,
    TaskForgeUnavailable,
    task_sub,
)

_WORKER_ROLES = {"worker", "remote-member"}

# U8 (61 §3): kernel/21 HTTP error codes -> TeamHarness MCP error vocabulary
# (contracts/error-codes.json). Codes without a counterpart stay verbatim so
# callers still see a stable machine code.
_TH_ERROR_CODE_MAP = {
    "invalid_transition": "illegal_transition",
    "terminal_state_immutable": "terminal_state_immutable",
    "review_not_passed": "review_not_passed",
    "self_review_forbidden": "self_review_forbidden",
    "approval_required": "approval_required",
    "frozen_unfreeze_requires_approval": "frozen_unfreeze_requires_approval",
    "submission_identity_required": "submission_identity_required",
    "submission_identity_mismatch": "submission_identity_mismatch",
    "submission_conflict": "submission_conflict",
    "cancellation_conflict": "cancellation_conflict",
    "result_digest_mismatch": "result_digest_mismatch",
    "result_status_mismatch": "result_status_mismatch",
    "cancel_reason_required": "cancel_reason_required",
    "attention_kind_invalid": "attention_kind_invalid",
    "unknown_decision_class": "unknown_decision_class",
}


def _translate_error_code(code: str, tool: str) -> str:
    """Map a kernel error code to the TeamHarness MCP vocabulary (U8)."""
    if not code:
        return code
    if code == "not_found":
        return "project_not_found" if tool == "projectflow" else "task_not_found"
    if code == "already_exists":
        return "project_already_exists" if tool == "projectflow" else "task_already_exists"
    return _TH_ERROR_CODE_MAP.get(code, code)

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


def _explicit_identity() -> str:
    """Configured worker identity, or '' when unset.

    The file-backed ack guard only cross-checks the assignee against the
    runtime identity when a trusted identity actually exists (taskflow.py
    _require_task_assignee); mirror that leniency so unconfigured dev
    setups are not rejected.
    """
    return str(os.getenv("AGENTTEAMS_WORKER_NAME", "")).strip()


def _room(arguments: dict[str, Any], payload: dict[str, Any]) -> str:
    return str(arguments.get("roomId") or payload.get("roomId") or payload.get("room_id") or "").strip()


def _task_view(task: dict[str, Any], room_id: str = "") -> dict[str, Any]:
    """Shape a kernel task into the TeamHarness task-meta vocabulary."""
    view: dict[str, Any] = {
        "task_id": task.get("id") or task.get("task_id") or "",
        "project_id": task.get("project_uid") or task.get("project_id") or "",
        "parent_task_id": task.get("parent_task_id") or "",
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
        return _error(tool, action, str(exc), code=_translate_error_code(exc.code or "conflict_version", tool), status=409)
    except TaskForgeError as exc:
        return _error(tool, action, str(exc), code=_translate_error_code(getattr(exc, "code", None) or "taskforge_error", tool), status=exc.status)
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
    # File-backed delegate refuses while the project is paused
    # (taskflow.py delegate_task pause gate); the kernel has no such gate,
    # so the adapter checks the project status first.
    try:
        project = client.get(f"/api/v1/projects/{project_id}")
    except TaskForgeError as exc:
        if exc.status != 404:
            raise
        project = None
    if project is not None and str(project.get("status") or "") == "paused":
        sources = [str(s) for s in (project.get("pause_sources") or [])]
        return _error("taskflow", "delegate_task", "project is paused (sources: %s)" % ", ".join(sources), code="project_paused", status=409)
    # #1640: Worker delegation is limited to executable leaf tasks; a
    # coordinating parent must have its subtasks delegated instead
    # (taskflow.py raises the same ValueError). The kernel has no
    # parent-in-task endpoint, so list the project and filter locally.
    try:
        listed = client.get("/api/v1/tasks", {"project_uid": project_id})
    except TaskForgeError:
        listed = {}
    for candidate in (listed.get("tasks") if isinstance(listed, dict) else None) or []:
        if isinstance(candidate, dict) and str(candidate.get("parent_task_id") or "") == task_id:
            return _error("taskflow", "delegate_task",
                          "delegate subtasks instead of their coordinating parent task",
                          code="invalid_request", status=400)
    # W2 protocol guard (shared with the file-backed path): with the switch
    # on, delegate requires a known r1..r6 decision class.
    decision_class = str(payload.get("decisionClass") or payload.get("decision_class") or "").strip()
    if _protocol_enforce_enabled():
        try:
            decision_class = _guard_delegate_decision_class(payload)
        except ProtocolGuardError as exc:
            return _error("taskflow", "delegate_task", exc.message, code=exc.error_code, status=400)
    existing = None
    try:
        existing = client.get(f"/api/v1/tasks/{task_id}")
    except TaskForgeError as exc:
        if exc.status != 404:
            raise
    if existing is not None:
        # The degraded plan_dag may have created this task already; the
        # kernel's POST /tasks is not idempotent for an existing id, so a
        # replayed delegate must never re-create.  The kernel assign action
        # is only valid from planned/prepared (state.go transition contract),
        # so mirror the file-backed delegate (taskflow.py): a retry for the
        # same assignee on an assigned task is an idempotent no-op; a
        # different assignee goes through /reassign (state stays put, the
        # kernel's task.reassigned path).
        status = str(existing.get("status") or "")
        current = str(existing.get("assignee_id") or "").strip()
        if assigned and status in {"planned", "prepared"}:
            if not current:
                # A degraded plan_dag may have created the task without an
                # assignee.  /assign only performs the state transition
                # (kernel contract), so set the assignee first via
                # /reassign, which works from any non-terminal state and
                # leaves the state unchanged.
                client.post(f"/api/v1/tasks/{task_id}/reassign",
                            {"assignee_type": "worker", "assignee_id": assigned})
            client.post(f"/api/v1/tasks/{task_id}/assign", {"assignee_type": "worker", "assignee_id": assigned})
            existing = _get_task(client, task_id)
        elif assigned and status == "assigned" and current != assigned:
            client.post(f"/api/v1/tasks/{task_id}/reassign", {"assignee_type": "worker", "assignee_id": assigned})
            existing = _get_task(client, task_id)
        elif assigned and status not in {"planned", "prepared", "assigned"}:
            return _error(
                "taskflow", "delegate_task",
                f"task is '{status}'; delegate_task can only prepare, assign or reassign it",
                code="invalid_transition", status=409,
            )
        # same-assignee retry on an assigned task: idempotent no-op (no POST)
        return {"ok": True, "tool": "taskflow", "action": "delegate_task", "task": _task_view(existing, room), "synced": True, "remote": True}
    body = {
        "id": task_id,
        "project_uid": project_id,
        "title": str(payload.get("title") or task_id),
        "description": str(payload.get("spec") or payload.get("description") or ""),
        "decision_class": decision_class,
        "assignee_type": "worker",
        "assignee_id": assigned,
    }
    created = client.post("/api/v1/tasks", body)
    if assigned:
        client.post(f"/api/v1/tasks/{task_id}/assign", {"assignee_type": "worker", "assignee_id": assigned})
        created = _get_task(client, task_id)
    return {"ok": True, "tool": "taskflow", "action": "delegate_task", "task": _task_view(created, room), "synced": True, "remote": True}


def _taskflow_ack(payload: dict[str, Any], room: str, role: str) -> dict[str, Any] | None:
    if role not in _WORKER_ROLES:
        return _error("taskflow", "ack_task", "ack_task requires worker or remote-member role", code="invalid_role", status=403)
    task_id = str(payload.get("taskId") or payload.get("task_id") or "").strip()
    if not task_id:
        return _error("taskflow", "ack_task", "taskId is required")
    client = _client()
    task = _get_task(client, task_id)
    cur = str(task.get("status") or "")
    # File-backed ack discipline (taskflow.py ack_task): only assigned /
    # in_progress tasks may be acknowledged (planned/prepared -> "delegate
    # it first"); a re-ack of an already-submitted task is a no-op.  The
    # kernel claim edge additionally allows start from planned, which the
    # TH protocol forbids, so the gate is applied here.
    if cur == "submitted":
        return {"ok": True, "tool": "taskflow", "action": "ack_task", "task": _task_view(task, room), "remote": True}
    if cur not in {"assigned", "in_progress"}:
        return _error("taskflow", "ack_task", "task is '%s'; delegate_task it first (ack_task requires an assigned task)" % cur, code="invalid_transition", status=409)
    assignee = str(task.get("assignee_id") or "").strip()
    identity = _explicit_identity()
    if assignee and identity and assignee != identity:
        return _error("taskflow", "ack_task", "task is assigned to %s, not runtime member %s" % (assignee, identity), code="assignee_mismatch", status=409)
    client.post(f"/api/v1/tasks/{task_id}/claim", {"holder_type": "worker", "holder_id": _identity(), "ttl_seconds": 300})
    task = _get_task(client, task_id)
    return {"ok": True, "tool": "taskflow", "action": "ack_task", "task": _task_view(task, room), "remote": True}


def _taskflow_submit(payload: dict[str, Any], room: str, role: str) -> dict[str, Any] | None:
    if role not in _WORKER_ROLES:
        return _error("taskflow", "submit_task", "submit_task requires worker or remote-member role", code="invalid_role", status=403)
    task_id = str(payload.get("taskId") or payload.get("task_id") or "").strip()
    if not task_id:
        return _error("taskflow", "submit_task", "taskId is required")
    client = _client()
    # Durable-ACK gate (taskflow.py submit_task L816-824): a worker may
    # submit only after a durable ack, i.e. from in_progress (or
    # resubmit, idempotently, from submitted).  The kernel transition
    # table also allows submit straight from planned/assigned, which the
    # TH protocol forbids, so the gate is applied here.
    current = _get_task(client, task_id)
    cur = str(current.get("status") or "")
    if cur not in {"in_progress", "submitted"}:
        return _error("taskflow", "submit_task", "task is '%s'; submit_task requires a durable acknowledgment: delegate the task first, then call ack_task" % cur, code="invalid_transition", status=409)
    status = str(payload.get("resultStatus") or payload.get("result_status") or payload.get("status") or "SUCCESS").strip().upper()
    if status not in {"SUCCESS", "SUCCESS_WITH_NOTES", "REVISION_NEEDED", "BLOCKED"}:
        return _error("taskflow", "submit_task", f"unsupported result status: {status}")
    result = {
        "status": status,
        "summary": str(payload.get("summary") or payload.get("notes") or ""),
        "deliverables": payload.get("deliverables") or [],
    }
    submission_id = str(payload.get("submissionId") or payload.get("submission_id") or uuid.uuid4().hex)
    task = client.post(
        f"/api/v1/tasks/{task_id}/submit",
        {"submission_id": submission_id, "result_status": status, "result": result},
        idempotency_key=str(payload.get("idempotencyKey") or payload.get("idempotency_key") or submission_id),
    )
    view = _task_view(task, room)
    view["review"] = None
    return {"ok": True, "tool": "taskflow", "action": "submit_task", "task": view, "submission_id": submission_id, "remote": True}


def _taskflow_cancel(payload: dict[str, Any], room: str, role: str) -> dict[str, Any] | None:
    if role != "leader":
        return _error("taskflow", "cancel_task", "cancel_task requires leader role", code="invalid_role", status=403)
    task_id = str(payload.get("taskId") or payload.get("task_id") or "").strip()
    reason = str(payload.get("reason") or payload.get("cancelReason") or payload.get("cancel_reason") or "").strip()
    if not task_id or not reason:
        return _error("taskflow", "cancel_task", "taskId and reason are required")
    client = _client()
    # G9 (BUG-5 follow-up): mirror the file-backed submission-identity fence
    # (taskflow.py:1831-1834, always on locally) so kernel-mode cancel is
    # equivalent regardless of the service's PROTOCOL_ENFORCE flag (the
    # kernel enforces it only when enforce is on: store.go:305-312).
    current = _get_task(client, task_id)
    persisted_sub = str(current.get("submission_id") or "").strip()
    requested_sub = str(payload.get("submissionId") or payload.get("submission_id") or "").strip()
    if persisted_sub and not requested_sub:
        return _error("taskflow", "cancel_task", "submissionId is required for the current task submission", code="submission_identity_required", status=409)
    if requested_sub and requested_sub != persisted_sub:
        return _error("taskflow", "cancel_task", "submissionId does not match the current task submission", code="submission_identity_mismatch", status=409)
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


def _taskflow_progress(payload: dict[str, Any], room: str, role: str) -> dict[str, Any] | None:
    if role not in _WORKER_ROLES:
        return _error("taskflow", "report_progress", "report_progress requires worker or remote-member role", code="invalid_role", status=403)
    task_id = str(payload.get("taskId") or payload.get("task_id") or "").strip()
    if not task_id:
        return _error("taskflow", "report_progress", "taskId is required")
    status = str(payload.get("status") or payload.get("progress") or "").strip()
    notes = str(payload.get("notes") or payload.get("note") or "").strip()
    client = _client()
    out = client.post(f"/api/v1/tasks/{task_id}/progress", {"status": status, "notes": notes})
    return {
        "ok": True, "tool": "taskflow", "action": "report_progress", "remote": True,
        "progress": {"status": status or str(out.get("status") or ""), "notes": notes},
        "persisted": bool(out.get("recorded")), "event_id": out.get("event_id"), "seq": out.get("seq"),
    }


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
    """Return a kernel-backed result, or None to use the file-backed path.

    None means "adapter off" (dispatch never runs) or an explicit
    pass-through: ``checkpoint_task`` targets the controller-plane task
    recovery API (shared/lib/task_recovery.py, etag CAS against the
    controller), not the service task module, so it keeps working in
    kernel mode without touching service routes or local meta state.
    """
    if not enabled():
        return None
    if action == "checkpoint_task":
        return None
    room = _room(arguments, payload)
    handlers = {
        "check_task": lambda: _taskflow_check(arguments, payload, room),
        "delegate_task": lambda: _taskflow_delegate(payload, role, room),
        "ack_task": lambda: _taskflow_ack(payload, room, role),
        "submit_task": lambda: _taskflow_submit(payload, room, role),
        "cancel_task": lambda: _taskflow_cancel(payload, room, role),
        "request_attention": lambda: _taskflow_attention(payload, room),
        "review_task": lambda: _taskflow_review(payload, room),
        "accept_task_result": lambda: _taskflow_accept(payload, role, room),
    }
    if action == "report_progress":
        return _call("taskflow", action, lambda: _taskflow_progress(payload, room, role))
    handler = handlers.get(action)
    if handler is None:
        return _error("taskflow", action, f"action {action!r} is not supported by the kernel adapter yet", code="unsupported_remote_action")
    return _call("taskflow", action, handler)


def _checklist_write(payload: dict[str, Any]) -> dict[str, Any]:
    """checklist.write: replace the task checklist (CAS via baseVersion)."""
    task_id = str(payload.get("taskId") or payload.get("task_id") or "").strip()
    if not task_id:
        return _error("checklist", "write", "taskId is required")
    items = payload.get("items")
    if not isinstance(items, list):
        return _error("checklist", "write", "items must be a list of {text, done} objects")
    normalized: list[dict[str, Any]] = []
    for item in items:
        if not isinstance(item, dict):
            return _error("checklist", "write", "each checklist item must be an object")
        normalized.append({
            "text": str(item.get("text") or "").strip(),
            "done": bool(item.get("done")),
        })
    if_match = None
    base_version = payload.get("baseVersion")
    if base_version not in (None, ""):
        if_match = str(int(base_version))
    client = _client()
    out = client.post(task_sub(task_id, "checklist"), {"items": normalized}, if_match=if_match)
    # the write response is the task view; re-read the checklist for the
    # fresh counters so the agent gets immediate done/total feedback
    detail = client.get(task_sub(task_id, "checklist"))
    return {
        "ok": True, "tool": "checklist", "action": "write", "remote": True,
        "task_id": task_id,
        "status": out.get("status") or "",
        "version": out.get("version"),
        "checklist": detail,
    }


def _checklist_get(payload: dict[str, Any]) -> dict[str, Any]:
    """checklist.get: read the task checklist with its counters."""
    task_id = str(payload.get("taskId") or payload.get("task_id") or "").strip()
    if not task_id:
        return _error("checklist", "get", "taskId is required")
    client = _client()
    detail = client.get(task_sub(task_id, "checklist"))
    return {
        "ok": True, "tool": "checklist", "action": "get", "remote": True,
        "task_id": task_id,
        "checklist": detail,
    }


def checklist(arguments: dict[str, Any]) -> dict[str, Any] | None:
    """Return a kernel-backed checklist result, or None when disabled."""
    if not enabled():
        return None
    action = str(arguments.get("action") or "").strip()
    if action == "write":
        return _call("checklist", action, lambda: _checklist_write(arguments))
    if action == "get":
        return _call("checklist", action, lambda: _checklist_get(arguments))
    return _error("checklist", action, f"action {action!r} is not supported by the kernel adapter", code="unsupported_remote_action")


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


def _accept_via_service(tool: str, payload: dict[str, Any]) -> dict[str, Any] | None:
    """Shared accept/reject against the kernel task API.

    The service is the authority for acceptance gates (hierarchy guard,
    checklist gate, protocol enforce) — the file-mode local gates in
    project/flow.py are intentionally NOT re-implemented here.
    """
    task_id = str(payload.get("taskId") or payload.get("task_id") or "").strip()
    if not task_id:
        return _error(tool, "accept_task_result", "taskId is required")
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
    return {"ok": True, "tool": tool, "action": "accept_task_result", "task": _task_view(task), "accepted": accepted, "remote": True}


def _project_accept(payload: dict[str, Any]) -> dict[str, Any] | None:
    return _accept_via_service("projectflow", payload)


def _taskflow_accept(payload: dict[str, Any], role: str, room: str) -> dict[str, Any] | None:
    if role != "leader":
        return _error("taskflow", "accept_task_result", "accept_task_result requires leader role", code="invalid_role", status=403)
    return _accept_via_service("taskflow", payload)


def _project_action(action: str, payload: dict[str, Any]) -> dict[str, Any] | None:
    project_id = str(payload.get("projectId") or payload.get("project_id") or "").strip()
    if not project_id:
        return _error("projectflow", action, "projectId is required")
    client = _client()
    # The kernel reference-counts pause sources (service projects.go
    # ProjectAction: pause adds the source, resume removes it, and an empty
    # source defaults to "user"). Tag the adapter's actions as
    # "teamharness" so its pause/resume pairs are not conflated with pauses
    # taken by a human "user" source.
    project = client.post(f"/api/v1/projects/{project_id}/{action}", {"source": "teamharness"})
    return {"ok": True, "tool": "projectflow", "action": f"{action}_project", "project": project, "remote": True}


# -- degraded plan_dag / ready_nodes ---------------------------------------
#
# The kernel task module has no plan or dependency-graph endpoint (K1/K2 in
# FACTS/DAG-LOOP.md): there is no batch plan write and no public endpoint
# exposing task dependencies.  This degraded slice therefore (a) validates
# and evaluates the DAG locally with the same rules the file-backed path
# uses, (b) reconciles every planned task against the kernel one by one
# (create when missing), and (c) overlays the authoritative remote task
# status onto the local structure.  Nothing is written to local meta state.
#
# Kernel -> TeamHarness status mapping: planned/prepared/assigned/
# in_progress/submitted/completed/cancelled map 1:1 (prepared degrades to
# planned, which TeamHarness treats as equally assignable); "revision" maps
# to "submitted" (TeamHarness has no revision status; a rejected submission
# stays submitted until re-reviewed).  Unknown statuses pass through.
#
# The kernel's POST /tasks is a plain insert (agentteams-service store.go:
# Store.Create) -- not idempotent for an existing task id -- so plan_dag only
# creates tasks missing remotely and delegate_task treats an existing task
# as create-or-assign (GET first).  plan_dag replays stay safe because the
# second run sees the tasks it created on the first.
_KERNEL_TO_TH_STATUS = {
    "planned": "planned",
    "prepared": "planned",
    "assigned": "assigned",
    "in_progress": "in_progress",
    "submitted": "submitted",
    "completed": "completed",
    "revision": "submitted",
    "cancelled": "cancelled",
}

_DEGRADED_PLAN_REASON = (
    "kernel task module has no plan/dependency endpoint; DAG structure "
    "validated locally, tasks reconciled one by one with the kernel, "
    "remote statuses overlaid (K1/K2 gap)"
)


def _map_status(status: Any) -> str:
    key = str(status or "").strip()
    return _KERNEL_TO_TH_STATUS.get(key, key)


def _remote_project(client: TaskForgeClient, project_id: str) -> dict[str, Any]:
    project = client.get(f"/api/v1/projects/{project_id}")
    if not isinstance(project, dict) or not project:
        raise ValueError(f"project {project_id!r} returned an empty view from the kernel")
    return project


def _remote_tasks_by_id(client: TaskForgeClient, project_id: str) -> dict[str, dict[str, Any]]:
    listed = client.get("/api/v1/tasks", {"project_uid": project_id})
    tasks = listed.get("tasks")
    tasks = tasks if isinstance(tasks, list) else []
    by_id: dict[str, dict[str, Any]] = {}
    for task in tasks:
        if isinstance(task, dict):
            by_id[str(task.get("id") or task.get("task_id") or "")] = task
    return by_id


def _plan_dag_view(project_id: str, payload: dict[str, Any], remote_project: dict[str, Any], tasks: list[dict[str, Any]]) -> dict[str, Any]:
    return {
        "project_id": project_id,
        "title": str(remote_project.get("name") or payload.get("title") or project_id),
        "status": str(remote_project.get("status") or "active"),
        "team_id": str(remote_project.get("owner_team_id") or payload.get("teamId") or payload.get("team_id") or ""),
        "plan_type": "dag",
        "tasks": tasks,
    }


def _overlay_remote(tasks: list[dict[str, Any]], remote_tasks: dict[str, dict[str, Any]]) -> None:
    for task in tasks:
        remote = remote_tasks.get(str(task.get("task_id") or ""))
        if remote is None:
            task["status"] = "planned"
            continue
        task["status"] = _map_status(remote.get("status") or "planned")
        task["assigned_to"] = str(remote.get("assignee_id") or task.get("assigned_to") or "")
        task["parent_task_id"] = str(remote.get("parent_task_id") or task.get("parent_task_id") or "")


def _projectflow_plan_dag(arguments: dict[str, Any], payload: dict[str, Any]) -> dict[str, Any]:
    from mcp.project import state as project_state

    project_id = str(payload.get("projectId") or payload.get("project_id") or "").strip()
    if not project_id:
        return _error("projectflow", "plan_dag", "projectId is required")
    raw_tasks = payload.get("tasks")
    if not isinstance(raw_tasks, list):
        return _error("projectflow", "plan_dag", "tasks must be a list", code="invalid_request")
    try:
        planned = project_state._normalize_tasks(raw_tasks, {})
        project_state._validate_task_graph(planned)
    except ValueError as exc:
        return _error("projectflow", "plan_dag", str(exc), code="invalid_request")
    raw_by_id = {
        str(task.get("taskId") or task.get("task_id") or ""): task
        for task in raw_tasks
        if isinstance(task, dict)
    }
    client = _client()
    remote_project = _remote_project(client, project_id)
    remote_tasks = _remote_tasks_by_id(client, project_id)
    # #1640 hierarchy: create a main task before its subtasks so the kernel
    # parent reference always resolves. The graph was validated above (cycles
    # rejected), so the ancestor walk terminates; a replay that already sees
    # the task remotely just skips it (the kernel has no parent-patch API, so
    # a remote task that predates its parent keeps no parent link).
    parent_by_id = {str(t["task_id"]): str(t.get("parent_task_id") or "") for t in planned}

    def _hierarchy_depth(task_id: str) -> int:
        depth, current, guard = 0, parent_by_id.get(task_id, ""), 0
        while current and guard <= 64:
            depth += 1
            current = parent_by_id.get(current, "")
            guard += 1
        return depth

    for task in sorted(planned, key=lambda item: _hierarchy_depth(str(item["task_id"]))):
        task_id = str(task["task_id"])
        if task_id in remote_tasks:
            continue
        raw = raw_by_id.get(task_id, {})
        assignee = str(raw.get("assignedTo") or raw.get("assigned_to") or "").strip()
        body: dict[str, Any] = {
            "id": task_id,
            "project_uid": project_id,
            "title": task["title"],
            "description": str(raw.get("description") or ""),
        }
        parent_task_id = str(task.get("parent_task_id") or "").strip()
        if parent_task_id:
            body["parent_task_id"] = parent_task_id
        if assignee:
            body["assignee_type"] = "worker"
            body["assignee_id"] = assignee
        created = client.post("/api/v1/tasks", body)
        if assignee:
            # Mirror delegate_task: the create call persists the assignee
            # fields but stays planned; /assign performs the transition.
            client.post(f"/api/v1/tasks/{task_id}/assign", {"assignee_type": "worker", "assignee_id": assignee})
            created = _get_task(client, task_id)
        remote_tasks[task_id] = created if isinstance(created, dict) and created else {}
    _overlay_remote(planned, remote_tasks)
    project_view = _plan_dag_view(project_id, payload, remote_project, planned)
    return {
        "ok": True,
        "tool": "projectflow",
        "action": "plan_dag",
        "project": project_view,
        "readyNodes": project_state._ready_nodes(project_view),
        "remote": True,
        "degraded": True,
        "degradedReason": _DEGRADED_PLAN_REASON,
    }


def _projectflow_ready_nodes(payload: dict[str, Any]) -> dict[str, Any]:
    from mcp.project import state as project_state

    project_id = str(payload.get("projectId") or payload.get("project_id") or "").strip()
    if not project_id:
        return _error("projectflow", "ready_nodes", "projectId is required")
    client = _client()
    remote_project = _remote_project(client, project_id)
    remote_tasks = _remote_tasks_by_id(client, project_id)
    raw_tasks = payload.get("tasks")
    reason = _DEGRADED_PLAN_REASON
    if isinstance(raw_tasks, list) and raw_tasks:
        try:
            planned = project_state._normalize_tasks(raw_tasks, {})
            project_state._validate_task_graph(planned)
        except ValueError as exc:
            return _error("projectflow", "ready_nodes", str(exc), code="invalid_request")
        _overlay_remote(planned, remote_tasks)
        project_view = _plan_dag_view(project_id, payload, remote_project, planned)
        return {
            "ok": True,
            "tool": "projectflow",
            "action": "ready_nodes",
            "project": project_view,
            "readyNodes": project_state._ready_nodes(project_view),
            "remote": True,
            "degraded": True,
            "degradedReason": reason,
        }
    # No plan structure supplied: the kernel cannot be asked for it (K1),
    # so readiness cannot be computed; report the remote tasks only.
    tasks_view = [
        {
            "task_id": str(task.get("id") or task.get("task_id") or ""),
            "title": str(task.get("title") or ""),
            "status": _map_status(task.get("status") or "planned"),
            "assigned_to": str(task.get("assignee_id") or ""),
            "parent_task_id": str(task.get("parent_task_id") or ""),
            "depends_on": [],
        }
        for task in remote_tasks.values()
    ]
    project_view = _plan_dag_view(project_id, payload, remote_project, tasks_view)
    return {
        "ok": True,
        "tool": "projectflow",
        "action": "ready_nodes",
        "project": project_view,
        "readyNodes": [],
        "remote": True,
        "degraded": True,
        "degradedReason": reason
        + "; no plan tasks supplied and the kernel does not expose the "
        "dependency graph, so readyNodes is empty -- pass the plan tasks "
        "(with depends_on) to compute readiness",
    }


# Loop actions have no kernel mapping at all (K3/K4 gaps, FACTS/DAG-LOOP.md):
# the kernel loop is scheduler-driven (occurrence -> iteration, scheduler is
# the only iteration writer, no stop_condition/iteration_template/task_id
# fields, no client write path, no public loop endpoints on the gateway).
_LOOP_UNAVAILABLE_DETAIL = {
    "plan_loop": (
        "kernel has no loop creation endpoint with TeamHarness loop semantics "
        "(K3 gap: no public POST /loops, no stop_condition/iteration_"
        "template/task_id fields; the kernel loop is scheduler-driven with a "
        "different status vocabulary)"
    ),
    "ready_loop_nodes": (
        "no TeamHarness loop can exist in the kernel (K3 gap), so there is "
        "nothing to compute readiness for remotely"
    ),
    "record_loop_iteration": (
        "kernel iterations are written exclusively by its scheduler; there is "
        "no client iteration write path with TeamHarness idempotent "
        "re-decision semantics (K4 gap)"
    ),
}


def _projectflow_unsupported_loop(action: str) -> dict[str, Any]:
    return _error("projectflow", action, _LOOP_UNAVAILABLE_DETAIL[action], code="unsupported_remote_action")


def projectflow(arguments: dict[str, Any], action: str, payload: dict[str, Any]) -> dict[str, Any] | None:
    if not enabled():
        return None
    handlers = {
        "create_project": lambda: _project_create(arguments, payload),
        "accept_task_result": lambda: _project_accept(payload),
        "complete_project": lambda: _project_action("complete", payload),
        "pause_project": lambda: _project_action("pause", payload),
        "resume_project": lambda: _project_action("resume", payload),
        "plan_dag": lambda: _projectflow_plan_dag(arguments, payload),
        "ready_nodes": lambda: _projectflow_ready_nodes(payload),
        "plan_loop": lambda: _projectflow_unsupported_loop("plan_loop"),
        "ready_loop_nodes": lambda: _projectflow_unsupported_loop("ready_loop_nodes"),
        "record_loop_iteration": lambda: _projectflow_unsupported_loop("record_loop_iteration"),
    }
    handler = handlers.get(action)
    if handler is None:
        return _error("projectflow", action, f"action {action!r} is not supported by the kernel adapter yet", code="unsupported_remote_action")
    return _call("projectflow", action, handler)
