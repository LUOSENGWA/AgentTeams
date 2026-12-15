# QwenPaw TeamHarness MCP env forwarding (C3-AT)

## Problem

Setting `TEAMHARNESS_PROTOCOL_ENFORCE=1` / `AGENTTEAMS_KERNEL_TASKFORGE=1` (or the E22
fault variables) on the worker container did not reach the TeamHarness MCP child.
QwenPaw's `_configure_builtin_plugin_mcp_clients` builds an explicit env allowlist;
worker health therefore reported `protocol.enforce=false` and `kernel.backend=file`
even though the container env was set.

## Fix (qwenpaw submodule branch `fix/teamharness-mcp-env`, commit `3856cd5`)

- `src/qwenpaw_worker/worker.py`: add `TEAMHARNESS_PROTOCOL_ENFORCE`,
  `AGENTTEAMS_KERNEL_TASKFORGE`, `TEAMHARNESS_FAULT_TOOL`, `TEAMHARNESS_FAULT_ACTION`,
  `TEAMHARNESS_FAULT_COUNT` to the allowlist for the TeamHarness builtin MCP server.
- `tests/test_worker_lifecycle.py::test_builtin_plugin_mcp_is_reconciled_through_api`:
  asserts all five values reach `created['teamharness']['env']`.
- Patch: `analysis/g022-qwenpaw-env-forward.patch` in the Millforge paper repo.
- Verification: worker image `agentteams-harness-qwenpaw:v1.2.9-g022alpha4`; in-pilot
  `/proc/<mcp>/environ` contained `TEAMHARNESS_PROTOCOL_ENFORCE=1` and
  `AGENTTEAMS_KERNEL_TASKFORGE=1`; `teamharness__health` returned `protocol.enforce=true`,
  `kernel.backend=controller`.

## Handoff

- AT line: cherry-pick qwenpaw `3856cd5` and update the qwenpaw submodule pointer.
- Main AT branch already carries the TeamHarness alpha commits `fa1667ed4`, `b618a5610`,
  and recovery fix `640aaaf0e`; env forwarding is in the qwenpaw submodule.
