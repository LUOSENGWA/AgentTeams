"""Handoff requester-route propagation (Phase B chain finding, 2026-11-17).

The leader must fold the handoff's source_route into its requester route so the
main task stores requester_reply_route and complete_task can notify the
original requester (otherwise main_task_completed is never emitted).
"""

import importlib.util
import sys
from pathlib import Path

PLUGIN_PATH = Path(__file__).resolve().parents[4] / "plugins/agentteams-teamharness/adapters/qwenpaw/plugin.py"


def _load():
    spec = importlib.util.spec_from_file_location("teamharness_plugin_under_test", PLUGIN_PATH)
    module = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    return module


def _event(**overrides):
    event = {
        "kind": "handoff",
        "source_route": {"target_session": "!src:mx", "target_user": "@admin:mx"},
    }
    event.update(overrides)
    return event


def test_handoff_source_route_becomes_requester_route():
    plugin = _load()
    route = plugin._handoff_requester_route(_event())
    assert route == {"channel": "matrix", "target_session": "!src:mx", "target_user": "@admin:mx"}


def test_non_handoff_kinds_are_ignored():
    plugin = _load()
    for kind in ("task_assigned", "task_submitted", "main_task_ready", "main_task_completed", ""):
        assert plugin._handoff_requester_route(_event(kind=kind)) is None


def test_invalid_source_route_is_ignored():
    plugin = _load()
    cases = [
        {},
        {"source_route": None},
        {"source_route": "x"},
        {"source_route": {"target_session": "room", "target_user": "@u:mx"}},
        {"source_route": {"target_session": "!r:mx", "target_user": "u"}},
        {"source_route": {"target_session": "!r:mx"}},
        {"source_route": {"target_user": "@u:mx"}},
    ]
    for case in cases:
        event = {"kind": "handoff"}
        event.update(case)
        assert plugin._handoff_requester_route(event) is None, case


def test_missing_event_is_ignored():
    plugin = _load()
    assert plugin._handoff_requester_route({}) is None
