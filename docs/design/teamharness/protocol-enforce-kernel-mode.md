# TeamHarness protocol-enforced kernel mode (AT C3) — alpha design note

## Purpose

In AgentTeams, Millforge is presented through TeamHarness: the runtime-native
strong binding owns task lifecycle, Matrix rooms, review and acceptance. AT C3
dual therefore means **MD + TeamHarness protocol-enforced kernel**
(`TEAMHARNESS_PROTOCOL_ENFORCE=1`), not an extra out-of-band kernel MCP that
agents can bypass. This note defines the mode, its observable fields, and what
the alpha currently enforces.

## Condition mapping

| Condition | Prompt | TeamHarness protocol.enforce | Kernel backend |
|---|---|---|---|
| C1-AT | compiled MD | off (default) | controller (`AGENTTEAMS_KERNEL_TASKFORGE=1`) |
| C3-AT | compiled MD | **on** (`TEAMHARNESS_PROTOCOL_ENFORCE=1`) | controller (task lifecycle) + W2 protocol guards |

C1-AT is not a clean MD-only arm: TeamHarness MCP is runtime-owned and cannot
be removed (see `analysis/phase2-agentteams-binding.md` §7.1). C3-AT adds the
W2 protocol guard layer on top of the same runtime kernel. Do not attach a
second Millforge kernel MCP for C3-AT: that produces dual bookkeeping and the
agent can complete through TeamHarness while the second kernel stays idle.

## What protocol.enforce currently guards (alpha 0.1.3)

- `delegate_task` must carry `decisionClass` r1..r6 (r3 recommended for delegation).
- Positive acceptance requires a passing review record; `review_not_passed` blocks.
- Reviewer must differ from submitter (`self_review_forbidden`).
- r1 result acceptance requires an independently resolved, trusted-human approval.
- Approval closure requires the trusted human runtime role; payload claims never authorize.
- Attention stall chain escalates open → blocked → frozen; frozen is released only by the approval channel.
- `health` now reports `protocol.enforce`, `kernel.backend`, `version` and `role` for audit.

The controller kernel path (`AGENTTEAMS_KERNEL_TASKFORGE=1`) independently enforces
review/acceptance transitions and r1 approval; `TEAMHARNESS_PROTOCOL_ENFORCE=1`
adds the W2 guards above and is observable from the MCP surface.

## Observability contract

`health` result (additive; existing `ok`/`status` remain):

```json
{"ok": true, "tool": "health", "status": "ok", "version": "0.1.3-alpha.1",
 "role": "leader", "protocol": {"enforce": true}, "kernel": {"backend": "controller"}}
```

Run manifests should record `protocol.enforce`, `kernel.backend`, TeamHarness
version and the condition mapping; old E3-AT C3 runs (mf kernel shim, enforce
off) are not valid C3-AT samples.

## PR scope (alpha)

- `plugins/teamharness/mcp/server.py`: health reports version/role/protocol.enforce/kernel.backend.
- `plugins/teamharness/mcp/common/tool_schemas.py`: health schema description.
- `plugins/tests/teamharness/test_health_observability.py`: 3 tests (env/config/kernel backend).
- This design note.

## Not in this PR

- Worker image release rebuild (must ship the alpha; `health.version` now makes a stale 0.1.0 package visible).
- A new Millforge-kernel MCP bridge (rejected in favour of TeamHarness as the AT kernel).
- AT C3 dev/test reruns: binding changes live in the Millforge evaluation repo; test set stays frozen.
