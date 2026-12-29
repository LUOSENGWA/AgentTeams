# tasksdetail-graph 20261229 — empty-graph DB synthesis for `tasks_detail`

## Problem

`fix/tasksdetail-db-fallback-20261229` + `fix/tasksdetail-nil-20261229`
(merged into live `all-useful-20261229k`) still left `tasks_detail` missing
on live: `readTasksDetail` in
`agentteams-controller/internal/server/project_handler.go` was driven by
`meta.Tasks` (graph tasks). R2/R3 DB-native projects have no `Tasks` in
`meta.json` (the workflow graph lives in the DB), so `taskIDs` was empty
and the function returned `nil` early — the DB fallback for missing
tasks was never reached. Live: T59 Seed3 `nodes: 0` and no `tasks_detail`;
file project DEV-SMOKE-01 (`nodes: 1`) got its 1 `tasks_detail` entry.

## Fix

Branch `fix/tasksdetail-graph-20261229`, base
`hotfix/integration-round53-20261229` (`3f875318d`); commit `5bc43b3cd`.

- Empty `taskIDs` (no graph tasks, incl. `loop` plans with empty
  `Loop.Tasks`): when `fallback` is configured and a
  `projectTasksReader` is set, synthesize the whole `tasks_detail` from
  `ListProjectTasks` DB rows via the new `tasksDetailFromDBAll` (DB row
  order, deduped by id); otherwise return `nil` as before.
- The row→`taskDetail` mapping is extracted into shared
  `dbRowToTaskDetail` (task_id/title/main_task_id/status/assigned_to/
  room_id, metadata fallback, etc.), used by both the empty-graph path
  and the existing missing-subset `tasksDetailFromDB`; `fetchDBTaskRows`
  shares the `ListProjectTasks` fetch/parse. Error/malformed/empty DB
  responses degrade to no entries (best-effort, never a workflow failure).
- File-first priority, DB fill for missing graph tasks, and the
  non-empty-graph behavior are unchanged (graph caller still overwrites
  `ParentTaskID` from the graph entry).

## Tests

New in `project_handler_tasksdetail_db_test.go`:
`TestGetProjectWorkflow_IncludeTasksEmptyGraphSynthesizesFromDB`,
`...EmptyLoopGraphSynthesizesFromDB`, `...EmptyGraphDBErrorDegrades`,
`...EmptyGraphMalformedDBDegrades`, `...EmptyGraphNoReaderStaysEmpty`.

```
go build ./...            # exit 0
go vet ./internal/server/ # exit 0
go test ./internal/server/ -run 'TestGetProjectWorkflow_IncludeTasks' -count=1 -v
  # 17/17 PASS, incl. 5 new empty-graph cases
go test ./internal/server/ -count=1   # ok 48.389s
```

No tracked docs changed; not pushed / not swapped.
