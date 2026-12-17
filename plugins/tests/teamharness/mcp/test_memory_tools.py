"""ATHP-MEMORY D2: TeamHarness memory tools.

The tests use only stdlib so they can run even where pytest is not
installed; pytest will discover the unittest classes as well.
"""
from __future__ import annotations

import json
import os
import sys
import unittest
from pathlib import Path
from unittest import mock


MCP_DIR = Path(__file__).resolve().parents[3] / "teamharness" / "mcp"
if str(MCP_DIR) not in sys.path:
    sys.path.insert(0, str(MCP_DIR))

import server  # noqa: E402

memory_tool = server.memory_tool


def _call_payload(result: dict) -> dict:
    return json.loads(result["content"][0]["text"])


class TestMemoryToolVisibility(unittest.TestCase):
    def test_default_tools_do_not_expose_memory(self) -> None:
        with mock.patch.dict(os.environ, {}, clear=False):
            os.environ.pop("AGENTTEAMS_MEMORY_TOOLS", None)
            names = {tool["name"] for tool in server.list_tools()}
        self.assertFalse(names & set(memory_tool.TOOL_NAMES))
        denied = _call_payload(server.call_tool("memory_search", {"query": "x"}))
        self.assertEqual(denied.get("error"), "unknown_tool")

    def test_enabled_tools_are_listed_and_callable(self) -> None:
        with mock.patch.dict(
            os.environ, {"AGENTTEAMS_MEMORY_TOOLS": "1"}, clear=False
        ):
            names = {tool["name"] for tool in server.list_tools()}
        self.assertTrue(set(memory_tool.TOOL_NAMES) <= names)

    def test_memory_schema_has_no_caller_identity_fields(self) -> None:
        with mock.patch.dict(os.environ, {"AGENTTEAMS_MEMORY_TOOLS": "1"}, clear=False):
            schema = next(tool for tool in server.list_tools() if tool["name"] == "memory_remember")
        properties = schema["inputSchema"]["properties"]
        self.assertNotIn("provenance", properties)
        self.assertNotIn("actor", properties)
        self.assertNotIn("on_behalf_of", properties)


class TestMemoryToolRequests(unittest.TestCase):
    def test_search_defaults_to_own_agent(self) -> None:
        calls: list[tuple[str, str]] = []

        def fake(method: str, path: str, **kwargs):
            calls.append((method, path))
            if path == "/api/v1/memory/anchors":
                return {"all": False, "anchors": ["agent:pi-lab-w1"]}
            return {"entries": [{"id": "mem_1", "text": "alpha"}]}

        with mock.patch.dict(
            os.environ,
            {"AGENTTEAMS_MEMORY_TOOLS": "1", "AGENTTEAMS_WORKER_NAME": "pi-lab-w1"},
            clear=False,
        ), mock.patch.object(memory_tool, "_controller_json", side_effect=fake):
            payload = memory_tool.dispatch("memory_search", {"query": "alpha", "limit": 1})
        self.assertTrue(payload["ok"])
        self.assertEqual(payload["anchor"], "agent:pi-lab-w1")
        self.assertEqual(payload["count"], 1)
        self.assertIn(
            "/api/v1/memory/anchors/agent:pi-lab-w1/search", calls[-1][1]
        )
        self.assertIn("q=alpha", calls[-1][1])

    def test_search_falls_back_to_single_team_anchor(self) -> None:
        def fake(method: str, path: str, **kwargs):
            if path == "/api/v1/memory/anchors":
                return {"all": False, "anchors": ["team:dsh-lab"]}
            return {"entries": []}

        with mock.patch.dict(
            os.environ,
            {"AGENTTEAMS_MEMORY_TOOLS": "1", "AGENTTEAMS_WORKER_NAME": "dsh-lab-lead"},
            clear=False,
        ), mock.patch.object(memory_tool, "_controller_json", side_effect=fake):
            payload = memory_tool.dispatch("memory_search", {"query": "status"})
        self.assertTrue(payload["ok"])
        self.assertEqual(payload["anchor"], "team:dsh-lab")

    def test_remember_sends_idempotency_header_and_no_provenance(self) -> None:
        seen: dict = {}

        def fake(method: str, path: str, **kwargs):
            seen.update(method=method, path=path, **kwargs)
            return {"id": "mem_1", "revision": 1}

        with mock.patch.dict(
            os.environ, {"AGENTTEAMS_MEMORY_TOOLS": "1"}, clear=False
        ), mock.patch.object(memory_tool, "_controller_json", side_effect=fake):
            payload = memory_tool.dispatch(
                "memory_remember",
                {
                    "anchor": "agent:pi-lab-w1",
                    "text": "remember this",
                    "idempotency_key": "stable-key",
                },
            )
        self.assertTrue(payload["ok"])
        self.assertEqual(seen["method"], "POST")
        self.assertEqual(seen["path"], "/api/v1/memory/anchors/agent:pi-lab-w1/entries")
        self.assertEqual(seen["headers"], {"Idempotency-Key": "stable-key"})
        self.assertEqual(
            seen["body"], {"content_type": "fact", "text": "remember this"}
        )
        self.assertNotIn("provenance", seen["body"])

    def test_search_filters_kind_and_limit(self) -> None:
        def fake(method: str, path: str, **kwargs):
            return {
                "entries": [
                    {"id": "1", "content_type": "fact"},
                    {"id": "2", "content_type": "note"},
                    {"id": "3", "content_type": "fact"},
                ]
            }

        with mock.patch.dict(
            os.environ, {"AGENTTEAMS_MEMORY_TOOLS": "1"}, clear=False
        ), mock.patch.object(memory_tool, "_controller_json", side_effect=fake):
            payload = memory_tool.dispatch(
                "memory_search",
                {"anchor": "agent:pi-lab-w1", "query": "x", "kind": "fact", "limit": 1},
            )
        self.assertEqual(payload["count"], 1)
        self.assertEqual(payload["entries"][0]["id"], "1")


if __name__ == "__main__":
    unittest.main()
