# Canonical native-operation fence recovery for uncertain plan and complete

## Context

In the A3 r3 self-review run (`r6sa-R6-SW-02-A3-r3`), all plan nodes completed,
the independent critic returned PASS, the main task was still `in_progress`
and no completion receipt existed. The Leader called `teamharness__task`
`action=complete` four times (empty `artifacts`, omitted `artifacts`, explicit
accepted artifact IDs, and a minimal report). Every call returned
`canonical_operation_requires_verification` with an authority snapshot showing
the task `in_progress` and every node `completed`. `force_finish` succeeded
because it uses its own ledger key.

## Root cause

`POST /api/v1/tasks/native-operations` stores one ledger entry per
authenticated actor and Task (`control/task-native/<hash>.json`, see
`canonicalNativeLedgerKey`), shared by every canonical action. The entry
records the last action, its arguments intent and its state.

In A3 r3:

1. The first `plan` committed, and its `finish` marked the ledger entry
   `verified`.
2. A later turn called `plan` again with different overview/node specs.
   `PlanTask` rejected it (`409 main task already has a different execution
   plan`) without mutating the task. The Harness adapter marked the shared
   entry `{action: "plan", state: "unknown"}`.
3. When the Leader later called `complete`, `begin` saw the non-verified
   `plan` entry. Existing recovery branches cover only a plan retry while
   uncommitted, `force_finish`, legacy amend/accept/submit cases, and a
   `complete` whose intent exactly matches the saved intent. Changing any
   complete argument changes the intent, so every `complete` returned
   `mode: "verify"` until `force_finish` used its separate key.

The fence itself is intentional: an uncertain canonical CLI call must not be
replayed or bypassed without proof. The gap was that an already committed plan
could leave the shared slot fencing unrelated follow-up actions, and a
`complete` that provably had no durable completion could not be corrected.

## Fix

`agentteams-controller/internal/server/task_native_operation.go` adds two
recovery branches in `NativeTaskOperation`. Both require `mode=begin`, the same
Task key, and an authoritative `main` task:

- `settledPlan`: the saved entry is `action=plan` in `unknown` or `started`
  state, the incoming action is not `plan`, and the authoritative main task
  stores a committed `planId`. `PlanTask` can never replace an existing plan,
  so no plan effect remains possible; the next action opens a new operation
  instead of inheriting the stale plan fence.
- `retryComplete`: the saved entry is `action=complete` in `unknown` state,
  the incoming action is `complete`, the authoritative task is `in_progress`,
  has no `completionId`, and every projected node of the committed plan is
  `completed`. A corrected completion (for example a fixed artifact selection
  or report) can then open a new operation. `CompleteTask`'s conditional
  main-task write and immutable report still permit only one completion to
  commit, so a retry cannot duplicate the durable effect.

`canonicalTaskNodesCompleted` requires a committed plan and every projected node
in `completed`; a missing plan or incomplete nodes keep the completion fence.

## Semantics

| Situation | Result |
| --- | --- |
| `complete` after an unknown/started `plan` once an authoritative `planId` exists | allowed (`execute`, new operation) |
| `plan` retry after a committed plan (same or changed arguments) | still `verify` |
| unknown/started `plan` with no committed `planId`, followed by another action | still `verify` |
| `complete` retry with changed arguments after an `unknown` complete when the main task is `in_progress`, has no completion, and all nodes are completed | allowed (`execute`, new operation) |
| `complete` retry while the saved complete is `started` | still `verify` |
| `complete` retry while nodes are incomplete or a completion is already durable | still `verify` |
| `force_finish` with a stale plan or complete fence | unchanged; separate key (`actor + force_finish + correctionID`) |
| unknown `amend` / `accept` / `submit` / `begin` / `cancel` recovery rules | unchanged |

## Tests

- `TestNativeCompleteAfterUncertainRejectedPlan` reproduces the A3 r3 fixture
  (committed plan, all nodes accepted, `in_progress`, no completion): it starts
  a conflicting second plan, observes `PlanTask` 409, marks the shared entry
  `unknown`, then completes with each of the four A3 argument variants and
  verifies the receipt. It fails on the base commit with `mode: "verify"` and
  passes with the fix.
- `TestNativeCompleteAfterStartedPlanForCommittedPlan`
- `TestNativeUnknownPlanStillFencesBeforeCommitAndForReplan`
- `TestNativeCompleteRetryRequiresNoDurableCompletion`
- `TestNativeForceFinishStillIndependentOfStalePlanFence`

Commands from `agentteams-controller`:

- `go test ./internal/server -count=1`
- `go test ./... -count=1`

Python tests were also run even though no Python source changed:
`pytest -q plugins/tests/teamharness/test_task_canonical.py
plugins/tests/teamharness/test_task_cli_tool.py
plugins/tests/teamharness/test_task_native.py
plugins/tests/teamharness/test_task_tool_receipt.py` (200 passed).

## Image rebuild

Only the Controller Go binary changed. Rebuild and redeploy
`agentteams-controller` and, for local/embedded installs,
`agentteams-embedded` (`make build-agentteams-controller` /
`make build-embedded`). `plugins/teamharness` Python and the Harness images
(`qwenpaw`, Manager/Leader/Worker) are unchanged; no Harness image rebuild is
required for this fix.
