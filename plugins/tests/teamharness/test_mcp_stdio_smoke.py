"""MCP stdio smoke test for the TeamHarness server entry point."""
from __future__ import annotations

import json
import re
import subprocess
import sys
from pathlib import Path

PLUGIN_ROOT = Path(__file__).resolve().parents[2] / "teamharness"
MANIFEST = PLUGIN_ROOT / "plugin.yaml"


def _manifest_version() -> str:
    text = MANIFEST.read_text(encoding="utf-8")
    match = re.search(r"^\s*version:\s*(\S+)\s*$", text, re.MULTILINE)
    assert match, "plugin.yaml has no metadata version"
    return match.group(1)


def test_mcp_stdio_initialize_and_tools_list() -> None:
    requests = "\n".join([
        json.dumps({"jsonrpc": "2.0", "id": 1, "method": "initialize"}),
        json.dumps({"jsonrpc": "2.0", "id": 2, "method": "tools/list"}),
        "",
    ])
    completed = subprocess.run(
        [sys.executable, str(PLUGIN_ROOT / "mcp" / "server.py")],
        input=requests,
        text=True,
        capture_output=True,
        cwd=PLUGIN_ROOT,
        timeout=30,
    )
    assert completed.returncode == 0, completed.stderr
    lines = [json.loads(line) for line in completed.stdout.splitlines() if line.strip()]
    init, tools = lines[0], lines[1]
    assert init["id"] == 1
    assert init["result"]["serverInfo"]["name"] == "teamharness"
    assert init["result"]["serverInfo"]["version"] == _manifest_version()
    assert init["result"]["capabilities"]["tools"] == {}
    names = {tool["name"] for tool in tools["result"]["tools"]}
    assert names == {"health", "message", "roomflow", "filesync", "artifact", "projectflow", "taskflow", "build_review_context"}
