# C3-AT enforce-active pilot findings (G-022, 2026-12-14/15)

## Verified

- With qwenpaw `3856cd5` + worker image `g022alpha4`, worker `teamharness__health`
  reports `protocol={enforce:true}`, `kernel={backend:controller}`.
- Leader under real `protocol.enforce=1` planned/delegated 3 nodes; controller accepted
  the DAG (`main assigned`; dev/critic/writer exec nodes).
- Dev worker started native execution with zero RecoveryConflict and wrote deliverables.

## Blocker (next fix)

Worker execution never transitioned `assigned -> in_progress`:
- shell `agt task begin` -> HTTP 409 `task execution changed` (native execution owns the
  execution identity; CLI process does not match).
- TeamHarness `task` submit -> `canonical_operation_requires_verification` (canonical
  native-operation ledger cannot confirm).
- `teamharness__taskflow ack_task` -> `invalid_transition: task is ''`.
- `teamharness__task` `files_put` initially saw the shared task workspace missing files
  because the agent wrote to `.qwenpaw/workspaces/default`; files later appeared in the
  shared task workspace snapshot.

## Candidate fixes
1. QwenPaw/controller auto-begin (`assigned -> in_progress`) when native execution starts;
   or TeamHarness `task` action `begin` using the native execution context before tools.
2. Worker prompt/addendum: require TeamHarness `task` begin before work; do not use
   `agt task begin` when native execution owns the task.
3. Align `files_put`/task workspace cwd so files are in the shared task workspace before
   publication.

Evidence: `analysis/g022-at-e3atk5-enforce-findings.md` (Millforge paper repo); archived
run `runs-invalid/e3atk5-sw-01-c3-s1-enforce-active-submit-blocked`.
