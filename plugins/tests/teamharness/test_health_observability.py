"""G-022: TeamHarness health reports protocol.enforce and kernel backend.

These fields let protocol-enforced AT conditions (Millforge AT C3 =
MD + TeamHarness protocol kernel) be verified from the MCP surface:
the binding can record protocol.enforce=true, kernel.backend=controller,
the installed TeamHarness version and the runtime role alongside the run.
"""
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


def _manifest_version() -> str:
    manifest = Path(__file__).resolve().parents[2] / "teamharness" / "plugin.yaml"
    for line in manifest.read_text(encoding="utf-8").splitlines():
        stripped = line.strip()
        if stripped.startswith("version:"):
            return stripped.split(":", 1)[1].strip()
    raise AssertionError("plugin.yaml carries no version")


def test_health_reports_enforce_off_and_controller_kernel(monkeypatch):
    monkeypatch.delenv("TEAMHARNESS_RUNTIME_CONFIG", raising=False)
    monkeypatch.delenv("TEAMHARNESS_PROTOCOL_ENFORCE", raising=False)
    monkeypatch.setenv("AGENTTEAMS_AGENT_ROLE", "leader")
    monkeypatch.setenv("AGENTTEAMS_KERNEL_TASKFORGE", "1")
    health = _health()
    assert health["ok"] is True and health["status"] == "ok"
    assert health["version"] == _manifest_version()
    assert health["role"] == "leader"
    assert health["protocol"] == {"enforce": False}
    assert health["kernel"] == {"backend": "controller"}


def test_health_reports_enforce_on_and_file_kernel(monkeypatch):
    monkeypatch.delenv("TEAMHARNESS_RUNTIME_CONFIG", raising=False)
    monkeypatch.setenv("TEAMHARNESS_PROTOCOL_ENFORCE", "1")
    monkeypatch.setenv("AGENTTEAMS_AGENT_ROLE", "worker")
    monkeypatch.setenv("AGENTTEAMS_KERNEL_TASKFORGE", "0")
    health = _health()
    assert health["protocol"] == {"enforce": True}
    assert health["kernel"] == {"backend": "file"}
    assert health["role"] == "worker"


def test_health_honours_runtime_config_enforce(monkeypatch, tmp_path):
    config = tmp_path / "runtime.json"
    config.write_text(json.dumps({"protocol": {"enforce": True}, "member": {"role": "critic"}}), encoding="utf-8")
    monkeypatch.setenv("TEAMHARNESS_RUNTIME_CONFIG", str(config))
    monkeypatch.delenv("TEAMHARNESS_PROTOCOL_ENFORCE", raising=False)
    monkeypatch.delenv("AGENTTEAMS_AGENT_ROLE", raising=False)
    monkeypatch.delenv("AGENTTEAMS_WORKER_ROLE", raising=False)
    health = _health()
    assert health["protocol"] == {"enforce": True}
    assert health["role"] == "critic"
