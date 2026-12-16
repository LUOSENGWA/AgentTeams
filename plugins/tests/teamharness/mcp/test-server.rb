#!/usr/bin/env ruby
# frozen_string_literal: true

require "json"
require "open3"
require "pathname"

repo_root = Pathname.new(__dir__).join("../../../..").expand_path
mcp_dir = repo_root / "plugins/teamharness/mcp"

def fail!(message)
  warn "ERROR: #{message}"
  exit 1
end

python_test = <<~PY
  import json
  import os
  import pathlib
  import sys

  sys.path.insert(0, str(pathlib.Path("#{mcp_dir}")))
  from server import handle_request

  init = handle_request({
      "jsonrpc": "2.0",
      "id": 1,
      "method": "initialize",
      "params": {},
  })
  if init["result"]["serverInfo"]["name"] != "teamharness":
      raise AssertionError(f"unexpected server info: {init!r}")

  tools = handle_request({
      "jsonrpc": "2.0",
      "id": 2,
      "method": "tools/list",
      "params": {},
  })["result"]["tools"]
  names = [tool["name"] for tool in tools]
  expected = ["health", "message", "roomflow", "filesync", "artifact", "projectflow", "taskflow", "build_review_context", "task"]
  if names != expected:
      raise AssertionError(f"unexpected tools: {names!r}")

  unknown = handle_request({
      "jsonrpc": "2.0",
      "id": 3,
      "method": "tools/call",
      "params": {"name": "missing", "arguments": {}},
  })
  payload = json.loads(unknown["result"]["content"][0]["text"])
  if payload.get("error") != "unknown_tool":
      raise AssertionError(f"unexpected unknown-tool response: {payload!r}")

  os.environ["AGENTTEAMS_AGENT_ROLE"] = "manager"
  manager_tools = handle_request({"id": 4, "method": "tools/list"})["result"]["tools"]
  manager_names = [tool["name"] for tool in manager_tools]
  if manager_names != ["health", "message", "filesync", "artifact", "task"]:
      raise AssertionError(f"Manager must not load team workflow tools: {manager_names!r}")
  message_schema = next(tool for tool in manager_tools if tool["name"] == "message")
  if "type" in message_schema["inputSchema"]["properties"]:
      raise AssertionError("Manager message schema must not offer Leader self-trigger fields")
  denied = handle_request({"id": 6, "method": "tools/call", "params": {
      "name": "message", "arguments": {"type": "PROJECT_REQUESTED"},
  }})
  if json.loads(denied["result"]["content"][0]["text"]).get("error") != "forbidden_action":
      raise AssertionError("Manager must not emit Leader self-triggers")
  for tool in ("projectflow", "taskflow", "roomflow"):
      denied = handle_request({"id": 5, "method": "tools/call", "params": {
          "name": tool, "arguments": {"action": "list", "role": "leader"},
      }})
      payload = json.loads(denied["result"]["content"][0]["text"])
      if payload.get("error") != "forbidden_tool":
          raise AssertionError(f"Manager bypassed role tools via role argument: {payload!r}")

  # F-G023-033: controller-kernel dev pilot hides legacy taskflow/projectflow
  # (runtime approval gate) by default; explicit override restores them.
  os.environ.pop("AGENTTEAMS_AGENT_ROLE", None)
  os.environ.pop("AGENTTEAMS_WORKER_ROLE", None)
  os.environ["AGENTTEAMS_KERNEL_TASKFORGE"] = "1"
  kernel_tools = handle_request({"id": 7, "method": "tools/list"})["result"]["tools"]
  kernel_names = [tool["name"] for tool in kernel_tools]
  if "taskflow" in kernel_names or "projectflow" in kernel_names:
      raise AssertionError(f"controller kernel must hide legacy workflow tools: {kernel_names!r}")
  denied = handle_request({"id": 8, "method": "tools/call", "params": {
      "name": "taskflow", "arguments": {"action": "list"},
  }})
  payload = json.loads(denied["result"]["content"][0]["text"])
  if payload.get("error") != "forbidden_tool":
      raise AssertionError(f"controller kernel must reject direct taskflow call: {payload!r}")
  os.environ["TEAMHARNESS_ALLOW_LEGACY_TASKFLOW"] = "1"
  allowed_tools = handle_request({"id": 9, "method": "tools/list"})["result"]["tools"]
  allowed_names = [tool["name"] for tool in allowed_tools]
  if "taskflow" not in allowed_names or "projectflow" not in allowed_names:
      raise AssertionError(f"explicit legacy override must restore tools: {allowed_names!r}")
  os.environ.pop("TEAMHARNESS_ALLOW_LEGACY_TASKFLOW")
  os.environ.pop("AGENTTEAMS_KERNEL_TASKFORGE")

  print(json.dumps({"ok": True, "tools": names, "kernel_tools": kernel_names}, ensure_ascii=False))
PY

stdout, stderr, status = Open3.capture3("python3", "-", stdin_data: python_test, chdir: repo_root.to_s)
fail!(["teamharness MCP server test failed", stderr, stdout].reject(&:empty?).join("\n")) unless status.success?

puts JSON.pretty_generate(JSON.parse(stdout))
