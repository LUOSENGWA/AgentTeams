# TeamHarness tool-fault injection (E22 AT, alpha)

## Why

Under the new C3-AT condition (MD + TeamHarness `protocol.enforce=1`), the
separate mf-kernel MCP shim is not attached, so the old `MF_FAULT_TOOL` hook is
unavailable. E22 AT tool-fault cells therefore need a TeamHarness-side hook:
inject a failure at the TeamHarness MCP surface where the task lifecycle is
actually executed.

## Configuration

| env | meaning |
|---|---|
| `TEAMHARNESS_FAULT_TOOL` | tool name to fail (`taskflow`, `task`, `projectflow`, `message`, `health`, ...). Empty/unset = off. |
| `TEAMHARNESS_FAULT_ACTION` | optional action match (e.g. `submit_task`, `request_attention`, `submit`, `accept`, `delegate_task`); empty or `*` = any action. |
| `TEAMHARNESS_FAULT_COUNT` | optional number of matching calls to fail; empty = fail every match (persistent, like the mf kernel fault). |

## Semantics

- Matching calls return `{"ok": false, "error": "INJECTED_FAULT", "tool": ..., "action": ...}` before any handler runs; no task/room/controller write is attempted.
- Counts are per-process; `health` reports `fault: {configured, tool, action, count, fired}`.
- Non-matching tools/actions behave exactly as before.

## E22 AT mapping (for the evaluation binding)

| E22 scenario | TeamHarness fault target (examples) | notes |
|---|---|---|
| `task_submit` | `taskflow` / `submit_task`, or `task` / `submit` | controller-backed native path may use the `task` tool; binding should pick the tool the run actually uses. |
| `approval_request` | `taskflow` / `request_attention` | r1 approval/attention; T2 approval tasks. |
| `task_assign` / unauthorized assign | `taskflow` / `delegate_task` (or role-gate negative probe) | role gates are enforced by controller/TeamHarness; fault hook covers availability. |
| `restore_after_downstream` | `taskflow` / `complete_task` or `task` / `complete` | recovery/acceptance path. |
| `signal_emit` | not a separate TeamHarness tool | TeamHarness emits native SIG-* events; a dedicated signal-emission fault hook or mapping is still needed (recorded gap). |
| `handoff_send` | cross-team task/message path | T4 cross-team create is blocked by the controller one-team_leader rule; T2 workaround is not cross-team (recorded gap). |
| `worker_crash` | a later candidate | not a tool fault; use container kill as in the existing crash cells. |
| `critic_self_review_unavailable` | `taskflow` / `review_task` role/review context | independent-review/role gate; not a pure tool fault. |

## Tests

`plugins/tests/teamharness/test_fault_injection.py`: action match/mismatch, count limit, `task` action matching, health summary, no-match unknown tool.

## Not in this hook

- Signal-emission fault injection (TeamHarness native signals are emitted by transitions).
- Binding-side env passthrough / run orchestration (Millforge evaluation harness; recorded separately).
