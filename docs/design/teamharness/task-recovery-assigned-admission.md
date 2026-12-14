# Native task recovery admission: allow `assigned` before worker begin

## Problem

Under TeamHarness leader plan/delegate, the controller creates child execution tasks in
`assigned` state. A QwenPaw worker starting native task execution can run its startup
recovery/admission path before the worker's own `begin`/ack transition lands. The
deployed matrix-channel `_stream_recovered_task` calls `Recovery.tools_current(identity)`,
which rejected any non-`in_progress` status:

```
task_recovery.RecoveryConflict: Task execution is already submitted or completed; only its owned tool return may settle
```

`TaskExecution.verify` already accepts `assigned|in_progress|submitted`; the shared
`Recovery.tools_current` guard (added for #1725) only allowed `in_progress`. That
mismatch deadlocked worker startup: the task could not be begun because the worker could
not admit/run its tools, and it could not run tools because the task was still `assigned`.

## Fix

`shared/lib/task_recovery.py`: allow `assigned` in addition to `in_progress` for
non-verification admission; `completed`/`submitted` still require an owned return.
Ownership/state/session guards are unchanged.

## Tests

`tests/test_task_recovery.py::test_assigned_execution_can_admit_tools_before_worker_begin`
(assigned admitted; submitted still conflicts).
`tests/test_task_recovery.py tests/test_task_operation.py tests/test_task_recovery_rpc.py` ->
**69 passed, 64 subtests passed**.

## Live evidence (dev-only)

Worker image `agentteams-harness-qwenpaw:v1.2.9-g022alpha3` = atfix5 + TeamHarness 0.1.3-alpha.1
(G-022 health/fault hook) + this `task_recovery.py`; workers also carry
`TEAMHARNESS_PROTOCOL_ENFORCE=1` and `AGENTTEAMS_KERNEL_TASKFORGE=1`.
Run `e3atk4-sw-01-c3-s1` (SW-01, C3 TeamHarness, dev-only): leader planned 3 nodes;
dev worker started native task execution with **zero RecoveryConflict**, created calc.py/
review.md/test.log/tests; task continued while this note was written.

## For AT-line merge

- Commit on `feat/project-task-room-attribution`: `fix(recovery): admit assigned execution before worker begin`.
- Files: `shared/lib/task_recovery.py`, `tests/test_task_recovery.py`, this note.
- Worker image rebuild recipe: copy the patched `shared/lib/task_recovery.py` to
  `/opt/agentteams/scripts/lib/task_recovery.py` (worker image); no controller change required
  for the recovery admission itself.
- No push/merge performed by this session; AT-line session reviews/merges/pushes.
