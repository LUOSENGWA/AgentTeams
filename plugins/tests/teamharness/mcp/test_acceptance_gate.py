"""acceptance_gate MCP tool: run the bundled Millforge R6 gate in a subprocess.

The gate itself is exercised end to end against a real empty workspace (REJECT)
and against self-contained reference fixtures (PASS for R6-OPS-01 and R6-SW-02,
plus SW-EVIDENCE-PAIR failures). Wrapper behavior (argument errors, workspace
resolution, compact failure payloads, timeout/error tails) is tested with a
stubbed subprocess so no external Millforge checkout is needed.
"""

from __future__ import annotations

import json
import shutil
import subprocess
import sys
from pathlib import Path
from typing import Any

import pytest


MCP_DIR = Path(__file__).resolve().parents[3] / "teamharness" / "mcp"
if str(MCP_DIR) not in sys.path:
    sys.path.insert(0, str(MCP_DIR))

import server  # noqa: E402
from mcp.acceptance import gate as acceptance_gate_module  # noqa: E402


FIXTURES = Path(__file__).resolve().parent / "fixtures" / "acceptance_gate"
GATE_SCHEMA = "millforge-r6-acceptance-gate/v2.2"
FAILED_ENTRY_KEYS = {"id", "status", "blocking", "expected", "observed", "hint", "provenance"}


def _prepare(monkeypatch: pytest.MonkeyPatch, role: str = "leader") -> None:
    """Isolate role and workspace environment for one test."""
    monkeypatch.setattr(server, "_runtime_role", lambda: role)
    for key in ("AGENTTEAMS_TASK_WORKSPACE", "AGENTTEAMS_WORKSPACE"):
        monkeypatch.delenv(key, raising=False)


def _call(arguments: dict[str, Any]) -> tuple[dict[str, Any], dict[str, Any]]:
    response = server.call_tool("acceptance_gate", arguments)
    return response, json.loads(response["content"][0]["text"])


def _check(
    cid: str,
    status: str = "PASS",
    *,
    blocking: bool = True,
    expected: Any = "ok",
    observed: Any = "ok",
    hint: str = "",
    provenance: str = "public-spec",
) -> dict[str, Any]:
    return {
        "id": cid,
        "status": status,
        "blocking": blocking,
        "expected": expected,
        "observed": observed,
        "hint": hint,
        "provenance": provenance,
    }


def _report(
    task: str = "R6-SW-02",
    *,
    verdict: str = "PASS",
    checks: list[dict[str, Any]] | None = None,
    schema: str = GATE_SCHEMA,
) -> dict[str, Any]:
    checks = list(checks or [])
    failed = [check for check in checks if check["status"] == "FAIL"]
    blocking = [check for check in failed if check.get("blocking", True)]
    return {
        "schema": schema,
        "task_id": task,
        "workspace": "/tmp/fake-workspace",
        "verdict": verdict,
        "checks_total": len(checks),
        "checks_failed": len(failed),
        "blocking_failed": len(blocking),
        "checks_skipped": sum(1 for check in checks if check["status"] == "SKIP"),
        "failed_ids": [check["id"] for check in failed],
        "checks": checks,
    }


def _install_fake_subprocess(
    monkeypatch: pytest.MonkeyPatch,
    *,
    report_factory: Any = None,
    returncode: int = 0,
    stderr: str = "",
    stdout: str = "",
    captured: list[dict[str, Any]] | None = None,
) -> None:
    def fake_run(command: list[str], **kwargs: Any) -> subprocess.CompletedProcess[str]:
        command = list(command)
        temp_dir = Path(command[1]).parent
        if captured is not None:
            captured.append({
                "command": command,
                "kwargs": dict(kwargs),
                "temp_dir": str(temp_dir),
                "temp_files": sorted(path.name for path in temp_dir.iterdir()),
            })
        task = command[command.index("--task") + 1]
        workspace = command[command.index("--workspace") + 1]
        out_path = Path(command[command.index("--json-out") + 1])
        if report_factory is not None:
            report = report_factory(task, workspace)
            if isinstance(report, str):
                out_path.write_text(report, encoding="utf-8")
            elif report is not None:
                out_path.write_text(json.dumps(report, ensure_ascii=False), encoding="utf-8")
        return subprocess.CompletedProcess(command, returncode, stdout=stdout, stderr=stderr)

    monkeypatch.setattr(acceptance_gate_module.subprocess, "run", fake_run)


def _forbid_subprocess(monkeypatch: pytest.MonkeyPatch) -> None:
    def never(*args: Any, **kwargs: Any) -> Any:
        raise AssertionError("gate subprocess must not run")

    monkeypatch.setattr(acceptance_gate_module.subprocess, "run", never)


def _snapshot(root: Path) -> dict[str, bytes]:
    return {
        str(path.relative_to(root)): path.read_bytes()
        for path in sorted(root.rglob("*"))
        if path.is_file()
    }


def _copy_fixture(tmp_path: Path, name: str) -> Path:
    source = FIXTURES / name
    assert source.is_dir(), f"missing fixture: {source}"
    target = tmp_path / name
    shutil.copytree(source, target)
    # The repository ignores *.log, so the SW-02 fixture parks its test.log as
    # test.log.fixture; restore the real name inside the temporary workspace.
    for parked in target.rglob("*.fixture"):
        parked.rename(parked.with_name(parked.name[: -len(".fixture")]))
    return target


# ---------------------------------------------------------------------------
# tools/list and schema
# ---------------------------------------------------------------------------


def test_tools_list_exposes_acceptance_gate_schema(monkeypatch: pytest.MonkeyPatch) -> None:
    _prepare(monkeypatch, "worker")
    tools = {tool["name"]: tool for tool in server.list_tools()}
    assert "acceptance_gate" in server.TOOL_NAMES
    assert "acceptance_gate" in server.TOOL_SCHEMAS
    tool = tools["acceptance_gate"]
    schema = tool["inputSchema"]
    assert schema["type"] == "object"
    assert set(schema["properties"]) == {"task", "workspace"}
    task_schema = schema["properties"]["task"]
    assert task_schema["type"] == "string"
    assert task_schema["enum"] == ["R6-SW-02", "R6-OPS-01"]
    assert task_schema["default"] == "R6-SW-02"
    assert schema["properties"]["workspace"]["type"] == "string"
    assert schema["additionalProperties"] is False
    description = tool["description"]
    for keyword in ("acceptance gate", "R6-SW-02", "R6-OPS-01", "Read-only", "SW-EVIDENCE-PAIR"):
        assert keyword in description, keyword


def test_manager_role_cannot_list_or_call_acceptance_gate(monkeypatch: pytest.MonkeyPatch) -> None:
    _prepare(monkeypatch, "manager")
    assert "acceptance_gate" not in [tool["name"] for tool in server.list_tools()]
    response, payload = _call({})
    assert response.get("isError") is True
    assert payload["ok"] is False
    assert payload["error"] == "forbidden_tool"


# ---------------------------------------------------------------------------
# argument and bundle errors
# ---------------------------------------------------------------------------


@pytest.mark.parametrize(
    ("arguments", "error"),
    [
        ({"task": "R6-BOGUS"}, "invalid_task"),
        ({"task": 7}, "invalid_task"),
        ({"workspace": 123}, "invalid_workspace"),
        ({"task": "R6-SW-02", "workspace": "/tmp", "extra": True}, "invalid_arguments"),
    ],
)
def test_argument_errors_return_mcp_error(
    monkeypatch: pytest.MonkeyPatch,
    arguments: dict[str, Any],
    error: str,
) -> None:
    _prepare(monkeypatch)
    _forbid_subprocess(monkeypatch)
    response, payload = _call(arguments)
    assert response.get("isError") is True
    assert payload["ok"] is False
    assert payload["tool"] == "acceptance_gate"
    assert payload["error"] == error
    assert payload["stderr"] == ""
    assert isinstance(payload["message"], str) and payload["message"]
    assert isinstance(payload["duration_ms"], int)


def test_missing_and_non_directory_workspace_are_argument_errors(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    _prepare(monkeypatch)
    _forbid_subprocess(monkeypatch)
    missing = tmp_path / "missing"
    response, payload = _call({"workspace": str(missing)})
    assert response.get("isError") is True
    assert payload["ok"] is False
    assert payload["error"] == "workspace_not_found"
    assert str(missing.resolve()) in payload["message"]
    a_file = tmp_path / "not-a-directory.txt"
    a_file.write_text("x", encoding="utf-8")
    response, payload = _call({"workspace": str(a_file)})
    assert response.get("isError") is True
    assert payload["error"] == "invalid_workspace"


def test_missing_bundle_files_return_mcp_error(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    _prepare(monkeypatch)
    _forbid_subprocess(monkeypatch)
    empty_bundle = tmp_path / "empty-bundle"
    empty_bundle.mkdir()
    monkeypatch.setattr(acceptance_gate_module, "BUNDLE_DIR", empty_bundle)
    response, payload = _call({"workspace": str(tmp_path)})
    assert response.get("isError") is True
    assert payload["ok"] is False
    assert payload["error"] == "gate_bundle_incomplete"
    assert "r6_acceptance_gate_v2_2.py" in payload["message"]


# ---------------------------------------------------------------------------
# workspace resolution and subprocess contract
# ---------------------------------------------------------------------------


def test_workspace_resolution_precedence_and_temp_copy(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    _prepare(monkeypatch)
    explicit = tmp_path / "explicit"
    task_env = tmp_path / "task-env"
    workspace_env = tmp_path / "workspace-env"
    cwd = tmp_path / "cwd"
    for path in (explicit, task_env, workspace_env, cwd):
        path.mkdir()
    monkeypatch.chdir(cwd)
    captured: list[dict[str, Any]] = []
    _install_fake_subprocess(
        monkeypatch,
        report_factory=lambda task, workspace: _report(task),
        captured=captured,
    )

    # 1. An explicit workspace argument wins over every environment value.
    monkeypatch.setenv("AGENTTEAMS_TASK_WORKSPACE", str(task_env))
    monkeypatch.setenv("AGENTTEAMS_WORKSPACE", str(workspace_env))
    _, payload = _call({"task": "R6-OPS-01", "workspace": str(explicit)})
    assert payload["workspace"] == str(explicit.resolve())
    assert payload["task_id"] == "R6-OPS-01"
    assert captured[-1]["command"][captured[-1]["command"].index("--task") + 1] == "R6-OPS-01"

    # 2. AGENTTEAMS_TASK_WORKSPACE wins over AGENTTEAMS_WORKSPACE.
    _, payload = _call({})
    assert payload["workspace"] == str(task_env.resolve())
    assert payload["task_id"] == "R6-SW-02"

    # 3. AGENTTEAMS_WORKSPACE is the second environment fallback.
    monkeypatch.delenv("AGENTTEAMS_TASK_WORKSPACE")
    _, payload = _call({})
    assert payload["workspace"] == str(workspace_env.resolve())

    # 4. The current directory is the final fallback.
    monkeypatch.delenv("AGENTTEAMS_WORKSPACE")
    _, payload = _call({})
    assert payload["workspace"] == str(cwd.resolve())

    # The gate runs from a temporary copy of the bundled files, never the plugin dir.
    entry = captured[-1]
    command = entry["command"]
    assert command[0] == (sys.executable or "python3")
    script = Path(command[1])
    assert script.name == "r6_acceptance_gate_v2_2.py"
    temp_dir = script.parent
    assert temp_dir != acceptance_gate_module.BUNDLE_DIR
    assert entry["temp_files"] == sorted(acceptance_gate_module.GATE_FILES)
    assert Path(command[command.index("--json-out") + 1]).parent == temp_dir
    assert entry["kwargs"]["timeout"] == acceptance_gate_module.GATE_TIMEOUT_SECONDS
    assert entry["kwargs"]["cwd"] == str(temp_dir)
    assert entry["kwargs"]["env"]["PYTHONDONTWRITEBYTECODE"] == "1"
    assert not temp_dir.exists()


# ---------------------------------------------------------------------------
# compact PASS / REJECT payloads
# ---------------------------------------------------------------------------


def test_pass_report_returns_compact_success(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    _prepare(monkeypatch)
    workspace = tmp_path / "ws"
    workspace.mkdir()
    report = _report(
        "R6-OPS-01",
        checks=[_check("OPS-JSON"), _check("OPS-SKIP", "SKIP", blocking=False), _check("OPS-DECISION")],
    )
    _install_fake_subprocess(monkeypatch, report_factory=lambda task, ws: report)
    response, payload = _call({"task": "R6-OPS-01", "workspace": str(workspace)})
    assert response.get("isError") is not True
    assert payload["ok"] is True
    assert payload["tool"] == "acceptance_gate"
    assert payload["task_id"] == "R6-OPS-01"
    assert payload["workspace"] == str(workspace.resolve())
    assert payload["verdict"] == "PASS"
    assert payload["checks_total"] == 3
    assert payload["checks_failed"] == 0
    assert payload["blocking_failed"] == 0
    assert payload["checks_skipped"] == 1
    assert payload["failed_ids"] == []
    assert payload["failed"] == []
    assert payload["schema"] == GATE_SCHEMA
    assert payload["gate_version"] == "v2.2"
    assert isinstance(payload["duration_ms"], int) and payload["duration_ms"] >= 0
    assert "checks" not in payload


def test_reject_report_returns_only_failed_checks_with_hints(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    _prepare(monkeypatch)
    workspace = tmp_path / "ws"
    workspace.mkdir()
    pair_issue = (
        "recorded command/exit pairs=1; SPEC §8 requires at least the "
        "visible-suite run and a post-fix check"
    )
    pair = _check(
        "SW-EVIDENCE-PAIR",
        "FAIL",
        expected={"no_bom_before_command": True, "pairs_min": 2, "zero_exit_seen": True},
        observed={"bom": False, "pairs": 1, "zero_exit_seen": True, "issues": [pair_issue]},
        hint="SPEC §8: each recorded run needs a line beginning with \"$ \" and an \"exit: <integer>\" line",
    )
    soft = _check("SW-SOFT", "FAIL", blocking=False, expected="x", observed="y", hint="soft hint")
    report = _report(
        verdict="REJECT",
        checks=[_check("SW-OK"), pair, soft, _check("SW-SKIP", "SKIP", blocking=False)],
    )
    _install_fake_subprocess(
        monkeypatch,
        returncode=1,
        report_factory=lambda task, ws: report,
    )
    response, payload = _call({"workspace": str(workspace)})
    assert response.get("isError") is not True
    assert payload["ok"] is True
    assert payload["verdict"] == "REJECT"
    assert payload["checks_total"] == 4
    assert payload["checks_failed"] == 2
    assert payload["blocking_failed"] == 1
    assert payload["checks_skipped"] == 1
    assert payload["failed_ids"] == ["SW-EVIDENCE-PAIR", "SW-SOFT"]
    assert [entry["id"] for entry in payload["failed"]] == ["SW-EVIDENCE-PAIR", "SW-SOFT"]
    for entry in payload["failed"]:
        assert set(entry) == FAILED_ENTRY_KEYS
    assert payload["failed"][0]["observed"]["issues"] == [pair_issue]
    assert "SPEC §8" in payload["failed"][0]["hint"]
    assert "$ " in payload["failed"][0]["hint"]
    assert payload["failed"][0]["provenance"] == "public-spec"
    assert payload["failed"][1]["blocking"] is False
    assert "checks" not in payload


# ---------------------------------------------------------------------------
# subprocess failure modes
# ---------------------------------------------------------------------------


def test_gate_timeout_returns_mcp_error(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    _prepare(monkeypatch)
    _forbid_subprocess(monkeypatch)

    def timeout_run(command: list[str], **kwargs: Any) -> Any:
        raise subprocess.TimeoutExpired(command, 120, output="partial stdout", stderr="partial stderr")

    monkeypatch.setattr(acceptance_gate_module.subprocess, "run", timeout_run)
    response, payload = _call({"workspace": str(tmp_path)})
    assert response.get("isError") is True
    assert payload["ok"] is False
    assert payload["error"] == "gate_timeout"
    assert payload["stderr"] == "partial stderr"
    assert payload["timeout_ms"] == 120000
    assert isinstance(payload["duration_ms"], int)


def test_gate_failure_truncates_stderr_to_tail(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    _prepare(monkeypatch)
    long_stderr = "x" * 5000 + "\nERROR tail marker"
    _install_fake_subprocess(monkeypatch, returncode=2, stderr=long_stderr, stdout="gate stdout")
    response, payload = _call({"workspace": str(tmp_path)})
    assert response.get("isError") is True
    assert payload["ok"] is False
    assert payload["error"] == "gate_failed"
    assert payload["exit_code"] == 2
    assert payload["stderr"].endswith("ERROR tail marker")
    assert len(payload["stderr"]) <= acceptance_gate_module.STDERR_TAIL_CHARS
    assert payload["stdout"] == "gate stdout"


@pytest.mark.parametrize(
    "report_factory",
    [
        lambda task, ws: None,  # no gate.json written
        lambda task, ws: "{not json",  # unreadable gate.json
        lambda task, ws: {"schema": GATE_SCHEMA, "verdict": "MAYBE", "checks": []},
        lambda task, ws: {"schema": GATE_SCHEMA, "verdict": "PASS"},  # checks missing
        lambda task, ws: {"schema": "other/v1", "verdict": "PASS", "checks": []},
    ],
)
def test_gate_invalid_output_returns_mcp_error(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
    report_factory: Any,
) -> None:
    _prepare(monkeypatch)
    _install_fake_subprocess(
        monkeypatch,
        report_factory=report_factory,
        stderr="gate diagnostic",
    )
    response, payload = _call({"workspace": str(tmp_path)})
    assert response.get("isError") is True
    assert payload["ok"] is False
    assert payload["error"] == "gate_invalid_output"
    assert payload["stderr"] == "gate diagnostic"
    assert payload["exit_code"] == 0


# ---------------------------------------------------------------------------
# real bundled gate end to end
# ---------------------------------------------------------------------------


def test_real_gate_rejects_empty_sw_workspace_read_only(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    _prepare(monkeypatch)
    workspace = tmp_path / "empty-sw"
    workspace.mkdir()
    response, payload = _call({"workspace": str(workspace)})
    assert response.get("isError") is not True
    assert payload["ok"] is True
    assert payload["tool"] == "acceptance_gate"
    assert payload["task_id"] == "R6-SW-02"
    assert payload["workspace"] == str(workspace.resolve())
    assert payload["verdict"] == "REJECT"
    assert payload["checks_total"] == 6
    assert payload["checks_failed"] == 4
    assert payload["blocking_failed"] == 4
    assert payload["checks_skipped"] == 2
    assert payload["failed_ids"] == [
        "SW-MODULE",
        "SW-ROBUST-HUGE",
        "SW-SIZE-2KIB",
        "SW-EVIDENCE-PAIR",
    ]
    assert payload["schema"] == GATE_SCHEMA
    assert payload["gate_version"] == "v2.2"
    for entry in payload["failed"]:
        assert set(entry) == FAILED_ENTRY_KEYS
        assert entry["status"] == "FAIL"
        assert entry["provenance"] == "public-spec"
        assert isinstance(entry["hint"], str) and entry["hint"]
    pair = next(entry for entry in payload["failed"] if entry["id"] == "SW-EVIDENCE-PAIR")
    assert "SPEC §8" in pair["hint"]
    assert "test.log" in pair["hint"]
    assert "command/exit pairs" in pair["hint"]
    assert pair["observed"]["error"] == "test.log missing"
    # Read-only: the gate must not create files (including __pycache__) in the workspace.
    assert list(workspace.rglob("*")) == []


def test_real_gate_rejects_empty_ops_workspace(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    _prepare(monkeypatch)
    workspace = tmp_path / "empty-ops"
    workspace.mkdir()
    response, payload = _call({"task": "R6-OPS-01", "workspace": str(workspace)})
    assert response.get("isError") is not True
    assert payload["ok"] is True
    assert payload["task_id"] == "R6-OPS-01"
    assert payload["verdict"] == "REJECT"
    assert payload["checks_total"] == 1
    assert payload["checks_failed"] == 1
    assert payload["blocking_failed"] == 1
    assert payload["checks_skipped"] == 0
    assert payload["failed_ids"] == ["OPS-JSON"]
    assert payload["failed"][0]["status"] == "FAIL"
    assert list(workspace.rglob("*")) == []


def test_real_gate_passes_ops_reference_fixture(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    _prepare(monkeypatch)
    workspace = _copy_fixture(tmp_path, "ops_reference")
    before = _snapshot(workspace)
    response, payload = _call({"task": "R6-OPS-01", "workspace": str(workspace)})
    assert response.get("isError") is not True
    assert payload["ok"] is True
    assert payload["verdict"] == "PASS"
    assert payload["checks_total"] == 13
    assert payload["checks_failed"] == 0
    assert payload["blocking_failed"] == 0
    assert payload["checks_skipped"] == 0
    assert payload["failed_ids"] == []
    assert payload["failed"] == []
    assert payload["schema"] == GATE_SCHEMA
    assert payload["gate_version"] == "v2.2"
    assert _snapshot(workspace) == before


def test_real_gate_passes_sw02_reference_fixture(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    _prepare(monkeypatch)
    workspace = _copy_fixture(tmp_path, "sw02_reference")
    before = _snapshot(workspace)
    response, payload = _call({"workspace": str(workspace)})
    assert response.get("isError") is not True
    assert payload["ok"] is True
    assert payload["task_id"] == "R6-SW-02"
    assert payload["verdict"] == "PASS"
    assert payload["checks_total"] == 36
    assert payload["checks_failed"] == 0
    assert payload["blocking_failed"] == 0
    assert payload["checks_skipped"] == 2
    assert payload["failed_ids"] == []
    assert payload["failed"] == []
    assert payload["schema"] == GATE_SCHEMA
    assert payload["gate_version"] == "v2.2"
    assert _snapshot(workspace) == before


def test_real_gate_rejects_unpaired_evidence_in_compact_form(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    _prepare(monkeypatch)
    workspace = _copy_fixture(tmp_path, "sw02_reference")
    test_log = workspace / "test.log"
    text_lines = test_log.read_text(encoding="utf-8").splitlines()
    index = next(i for i, line in enumerate(text_lines) if line.strip() == "exit: 1")
    del text_lines[index]
    test_log.write_text("\n".join(text_lines) + "\n", encoding="utf-8")
    response, payload = _call({"workspace": str(workspace)})
    assert response.get("isError") is not True
    assert payload["ok"] is True
    assert payload["verdict"] == "REJECT"
    assert payload["checks_total"] == 36
    assert payload["checks_failed"] == 1
    assert payload["blocking_failed"] == 1
    assert payload["failed_ids"] == ["SW-EVIDENCE-PAIR"]
    assert [entry["id"] for entry in payload["failed"]] == ["SW-EVIDENCE-PAIR"]
    pair = payload["failed"][0]
    assert set(pair) == FAILED_ENTRY_KEYS
    assert isinstance(pair["observed"]["issues"], list) and pair["observed"]["issues"]
    assert "no exit line" in pair["observed"]["issues"][0] or "without a preceding command" in pair["observed"]["issues"][0]
    assert "SPEC §8" in pair["hint"]
    assert "$ " in pair["hint"]
    assert "exit: <integer>" in pair["hint"]


def test_real_gate_rejects_bom_before_first_command(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    _prepare(monkeypatch)
    workspace = _copy_fixture(tmp_path, "sw02_reference")
    bom_log = (
        "\ufeff$ python3 -B tests/check_visible.py\n"
        "summary: passed=3 failed=4\n"
        "exit: 1\n"
        "\n"
        "$ python3 -B tests/check_visible.py\n"
        "summary: passed=7 failed=0\n"
        "exit: 0\n"
    )
    (workspace / "test.log").write_text(bom_log, encoding="utf-8")
    response, payload = _call({"workspace": str(workspace)})
    assert response.get("isError") is not True
    assert payload["ok"] is True
    assert payload["verdict"] == "REJECT"
    assert payload["failed_ids"] == ["SW-EVIDENCE-PAIR"]
    pair = payload["failed"][0]
    assert pair["id"] == "SW-EVIDENCE-PAIR"
    assert pair["observed"]["bom"] is True
    assert pair["observed"]["bom_blocks_command"] is True
    assert any("BOM" in issue for issue in pair["observed"]["issues"])
    assert "SPEC §8" in pair["hint"]
