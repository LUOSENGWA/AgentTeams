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

## Follow-up (e3atk5–e3atk9, 2026-12-15)

- e3atk5 (enforce=true/controller, leader plan): dev executed; task assigned; shell agt task begin
  409 task execution changed; TeamHarness submit canonical_operation_requires_verification.
- Controller upgraded to current-branch arm64 build (g022-arm64, backup v1.2.9):
  e3atk7 still assigned; controller upgrade alone not sufficient.
- Binding addendum begin-first (worker must call teamharness task action=begin before work;
  no agt mutations): e3atk8 worker called begin first and wrote into the shared task workspace.
  First begin returned 409 canonical_operation_requires_verification (native execution identity/
  workspace not ready yet). Manual agt task begin with the MCP AGENTTEAMS_PROCESS_ID + shared
  dir succeeded and set the execution to in_progress, proving the begin path works once the
  native execution is ready; however the earlier failed canonical begin left an unknown
  native-operation ledger slot that still fenced subsequent TeamHarness submit.
- Candidate fixes (next):
  1. TeamHarness task begin retry while task is still assigned (controller retryBegin clears the
     unknown slot once the task is in_progress); prompt/addendum retry tested in e3atk9.
  2. Controller native-operation ledger: recover an uncertain begin from authoritative
     in_progress execution state so later submit is not fenced.
  3. QwenPaw auto-begin once native execution identity/workspace are ready (before agent turn).
- Evidence: analysis/g022-at-begin-ledger-findings.md (Millforge paper repo); archived runs
  runs-invalid/e3atk5..e3atk8-*.

- e3atk9 (begin-retry addendum): 4 retries with wait/get all returned canonical_operation_requires_verification; task stayed assigned; prompt-level retry insufficient -> implement code-level begin retry/ledger recovery/auto-begin.

- e3atk11 (binding auto-begin workaround, AGENTTEAMS_AUTO_BEGIN=1): dev/critic auto-begun; dev worked in shared workspace, files_put/list ok; TeamHarness submit still canonical_operation_requires_verification (failureStage=cli, httpStatus=409); manual direct agt task submit succeeded -> dev exec completed; critic reviewing. Next: canonical submit/native-op fence fix; leader review/accept; automated submit.
