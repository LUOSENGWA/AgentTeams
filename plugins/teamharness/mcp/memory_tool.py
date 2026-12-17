# ATHP-MEMORY D2: runtime-facing memory tools backed by the controller
# Memory API. The platform owns content, identity, ACL and audit; this
# bridge never stores content locally and never accepts caller identity or
# provenance fields.
from __future__ import annotations

import json
import os
import urllib.error
import urllib.parse
import urllib.request
import uuid
from pathlib import Path
from typing import Any

TOOL_NAMES = ("memory_search", "memory_read", "memory_remember")

_TRUTHY = {"1", "true", "yes", "on"}
_TIMEOUT_SECONDS = 20


class MemoryToolError(Exception):
    """A model-visible memory tool failure with a stable code."""

    def __init__(self, code: str, message: str):
        super().__init__(message)
        self.code = code
        self.message = message


def enabled() -> bool:
    return os.environ.get("AGENTTEAMS_MEMORY_TOOLS", "").strip().lower() in _TRUTHY


def _controller_url() -> str:
    url = os.environ.get("AGENTTEAMS_CONTROLLER_URL", "").strip().rstrip("/")
    if not url:
        raise MemoryToolError("controller_unavailable", "controller URL is not configured")
    return url


def _token() -> str:
    token = os.environ.get("AGENTTEAMS_AUTH_TOKEN", "").strip()
    if not token:
        token_file = os.environ.get("AGENTTEAMS_AUTH_TOKEN_FILE", "").strip()
        if token_file:
            try:
                token = Path(token_file).read_text(encoding="utf-8").strip()
            except OSError:
                token = ""
    if not token:
        raise MemoryToolError("unauthorized", "worker credential is not configured")
    return token


def _error_code(status: int, payload: Any) -> str:
    # Do not leak authorization/existence information to the model. The HTTP
    # face keeps its 403/404 contract; this bridge normalizes them.
    if status in (403, 404):
        return "not_found"
    if status == 401:
        return "unauthorized"
    if status in (400, 428):
        return "invalid_request"
    if status == 409:
        if isinstance(payload, dict):
            code = str(payload.get("code") or "").strip()
            if code in ("idempotency_conflict", "already_exists", "revision_conflict"):
                return code
        return "conflict"
    if status >= 500:
        return "upstream_unavailable"
    return "http_error"


def _controller_json(
    method: str,
    path: str,
    *,
    body: dict[str, Any] | None = None,
    headers: dict[str, str] | None = None,
) -> Any:
    data = json.dumps(body).encode("utf-8") if body is not None else None
    request_headers = {"Authorization": "Bearer " + _token()}
    if data is not None:
        request_headers["Content-Type"] = "application/json"
    if headers:
        request_headers.update(headers)
    request = urllib.request.Request(
        _controller_url() + path, data=data, headers=request_headers, method=method
    )
    try:
        with urllib.request.urlopen(request, timeout=_TIMEOUT_SECONDS) as response:
            raw = response.read().decode("utf-8")
    except urllib.error.HTTPError as exc:
        try:
            payload = json.loads(exc.read().decode("utf-8"))
        except (ValueError, OSError):
            payload = None
        raise MemoryToolError(_error_code(exc.code, payload),
                              "memory request was rejected") from exc
    except (urllib.error.URLError, OSError) as exc:
        raise MemoryToolError("upstream_unavailable",
                              "memory controller is unavailable") from exc
    try:
        return json.loads(raw)
    except ValueError as exc:
        raise MemoryToolError("upstream_unavailable",
                              "memory controller returned an unreadable response") from exc


def _anchor_path(anchor: str) -> str:
    return urllib.parse.quote(anchor, safe=":@")


def _entry_path(anchor: str, entry_id: str) -> str:
    return (
        "/api/v1/memory/anchors/"
        + _anchor_path(anchor)
        + "/entries/"
        + urllib.parse.quote(entry_id, safe=":@")
    )


def _authorized_anchors() -> list[str]:
    payload = _controller_json("GET", "/api/v1/memory/anchors")
    if not isinstance(payload, dict):
        raise MemoryToolError("upstream_unavailable", "invalid memory anchors response")
    anchors = payload.get("anchors")
    if not isinstance(anchors, list):
        raise MemoryToolError("upstream_unavailable", "invalid memory anchors response")
    return [str(anchor).strip() for anchor in anchors if str(anchor).strip()]


def _resolve_anchor(arguments: dict[str, Any]) -> str:
    explicit = str(arguments.get("anchor") or "").strip()
    if explicit:
        return explicit
    anchors = _authorized_anchors()
    worker_name = os.environ.get("AGENTTEAMS_WORKER_NAME", "").strip()
    own_agent = "agent:" + worker_name if worker_name else ""
    if own_agent and own_agent in anchors:
        return own_agent
    if len(anchors) == 1:
        return anchors[0]
    raise MemoryToolError(
        "anchor_required",
        "anchor is required when the caller has no single default memory scope",
    )


def _require_text(arguments: dict[str, Any], field: str) -> str:
    value = str(arguments.get(field) or "").strip()
    if not value:
        raise MemoryToolError("invalid_request", field + " is required")
    return value


def memory_search(arguments: dict[str, Any]) -> dict[str, Any]:
    query = _require_text(arguments, "query")
    mode = str(arguments.get("mode") or "keyword").strip().lower()
    if mode not in ("keyword", "hybrid"):
        raise MemoryToolError("invalid_request", "mode must be keyword or hybrid")
    anchor = _resolve_anchor(arguments)
    params = {"q": query, "mode": mode}
    payload = _controller_json(
        "GET",
        "/api/v1/memory/anchors/" + _anchor_path(anchor) + "/search?" + urllib.parse.urlencode(params),
    )
    entries = payload.get("entries") if isinstance(payload, dict) else None
    if not isinstance(entries, list):
        raise MemoryToolError("upstream_unavailable", "invalid memory search response")
    kind = str(arguments.get("kind") or "").strip()
    if kind:
        entries = [entry for entry in entries if str(entry.get("content_type") or "") == kind]
    limit = arguments.get("limit")
    if isinstance(limit, int) and limit > 0:
        entries = entries[:limit]
    return {
        "ok": True,
        "tool": "memory_search",
        "anchor": anchor,
        "mode": mode,
        "entries": entries,
        "count": len(entries),
    }


def memory_read(arguments: dict[str, Any]) -> dict[str, Any]:
    entry_id = _require_text(arguments, "entry_id")
    anchor = _resolve_anchor(arguments)
    entry = _controller_json("GET", _entry_path(anchor, entry_id))
    return {
        "ok": True,
        "tool": "memory_read",
        "anchor": anchor,
        "entry": entry,
    }


def memory_remember(arguments: dict[str, Any]) -> dict[str, Any]:
    text = _require_text(arguments, "text")
    anchor = _resolve_anchor(arguments)
    content_type = str(arguments.get("content_type") or "fact").strip() or "fact"
    idempotency_key = str(arguments.get("idempotency_key") or "").strip() or uuid.uuid4().hex
    entry = _controller_json(
        "POST",
        "/api/v1/memory/anchors/" + _anchor_path(anchor) + "/entries",
        body={"content_type": content_type, "text": text},
        headers={"Idempotency-Key": idempotency_key},
    )
    return {
        "ok": True,
        "tool": "memory_remember",
        "anchor": anchor,
        "entry": entry,
    }


_HANDLERS = {
    "memory_search": memory_search,
    "memory_read": memory_read,
    "memory_remember": memory_remember,
}


def dispatch(name: str, arguments: dict[str, Any] | None = None) -> dict[str, Any]:
    if name not in _HANDLERS:
        return {"ok": False, "tool": name, "error": "unknown_tool"}
    try:
        return _HANDLERS[name](arguments or {})
    except MemoryToolError as exc:
        return {"ok": False, "tool": name, "error": exc.code, "message": exc.message}
