"""G-022: TeamHarness tool-fault injection hook (E22 AT under the new C3-AT)."""
from __future__ import annotations
import json
import sys
from pathlib import Path

MCP_DIR = Path(__file__).resolve().parents[2] / "teamharness" / "mcp"
if str(MCP_DIR) not in sys.path:
    sys.path.insert(0, str(MCP_DIR))
import server  # noqa: E402


def _health() -> dict:
    response = server.handle_request({
        "id": 1,
        "method": "tools/call",
        "params": {"name": "health", "arguments": {}},
    })
    return json.loads(response["result"]["content"][0]["text"])


def _call(name: str, arguments: dict) -> dict:
    result = server.call_tool(name, arguments)
    return json.loads(result["content"][0]["text"])


def _clear_fault_env(monkeypatch) -> None:
    monkeypatch.delenv("TEAMHARNESS_FAULT_TOOL", raising=False)
    monkeypatch.delenv("TEAMHARNESS_FAULT_ACTION", raising=False)
    monkeypatch.delenv("TEAMHARNESS_FAULT_COUNT", raising=False)
    server._FAULT_COUNTS.clear()


def test_fault_action_match_returns_injected_fault(monkeypatch):
    _clear_fault_env(monkeypatch)
    monkeypatch.setenv("TEAMHARNESS_FAULT_TOOL", "taskflow")
    monkeypatch.setenv("TEAMHARNESS_FAULT_ACTION", "submit_task")
    server._FAULT_COUNTS.clear()
    out = _call("taskflow", {"action": "submit_task", "payload": {"taskId": "t1"}})
    assert out["ok"] is False
    assert out["error"] == "INJECTED_FAULT"
    assert out["tool"] == "taskflow"
    assert out["action"] == "submit_task"
    assert server._fault_summary()["fired"] == 1


def test_fault_action_mismatch_does_not_intercept(monkeypatch):
    _clear_fault_env(monkeypatch)
    monkeypatch.setenv("TEAMHARNESS_FAULT_TOOL", "taskflow")
    monkeypatch.setenv("TEAMHARNESS_FAULT_ACTION", "accept_task_result")
    health = _health()
    assert health["ok"] is True
    assert health["fault"]["configured"] is True
    assert health["fault"]["fired"] == 0


def test_fault_count_limits_matches(monkeypatch):
    _clear_fault_env(monkeypatch)
    monkeypatch.setenv("TEAMHARNESS_FAULT_TOOL", "health")
    monkeypatch.setenv("TEAMHARNESS_FAULT_ACTION", "*")
    monkeypatch.setenv("TEAMHARNESS_FAULT_COUNT", "1")
    first = _call("health", {})
    assert first["error"] == "INJECTED_FAULT" and first["tool"] == "health"
    second = _call("health", {})
    assert second["ok"] is True and second["status"] == "ok"
    assert second["fault"]["fired"] == 1


def test_task_tool_action_is_matched(monkeypatch):
    _clear_fault_env(monkeypatch)
    monkeypatch.setenv("TEAMHARNESS_FAULT_TOOL", "task")
    monkeypatch.setenv("TEAMHARNESS_FAULT_ACTION", "submit")
    out = _call("task", {"action": "submit", "taskId": "exec-1"})
    assert out["error"] == "INJECTED_FAULT"
    assert out["tool"] == "task" and out["action"] == "submit"


def test_health_reports_fault_not_configured(monkeypatch):
    _clear_fault_env(monkeypatch)
    health = _health()
    assert health["fault"] == {"configured": False}


def test_unknown_tool_still_reported_when_fault_does_not_match(monkeypatch):
    _clear_fault_env(monkeypatch)
    monkeypatch.setenv("TEAMHARNESS_FAULT_TOOL", "taskflow")
    out = _call("no_such_tool", {})
    assert out["error"] == "unknown_tool"
