# tasksdetail-nil 20261229 — includeTasks DB fallback with nil caller

## Problem

`fix/tasksdetail-db-fallback-20261229` (round-52, live `all-useful-20261229j`)
added a DB fallback for `includeTasks` in
`agentteams-controller/internal/server/project_handler.go`, but gated it on
`caller != nil`. On cli-token / proxy paths `authpkg.CallerFromContext`
returns nil, so the fallback never fired and `tasks_detail` stayed missing
on live.

## Fix

Branch `fix/tasksdetail-nil-20261229`, base `hotfix/integration-round52-20261229`.

`project_handler.go` GetProjectWorkflow: drop the `caller != nil` gate.
When a caller is present, claims still come from `taskForgeClaims` (unchanged).
When the caller is nil, mint system claims instead:

```go
claims = taskforge.Claims{
    ActorType: taskforge.ActorSystem, ActorID: "controller",
    Audience:  h.claimsAudience,
    RequestID: r.Header.Get("X-Request-Id"), TraceID: r.Header.Get("X-Trace-Id"),
    IssuedAt:  time.Now().Unix(),
}
```

Same `ActorSystem`/`"controller"` shape as
`agentteams-controller/internal/taskforge/gateway.go:742`. The
`ProjectUID` backfill (`meta.ProjectID`) applies to both branches.

## Tests

New: `TestGetProjectWorkflow_IncludeTasksDBFallbackNilCallerUsesSystemClaims`
(request without caller in context; asserts DB called once, claims are
`system`/`controller`, `tasks_detail` filled from DB for the missing task).
`fakeProjectTasksDBReader` now records `lastClaims`.

```
go build ./...            # exit 0
go vet ./internal/server/ # exit 0
go test ./internal/server/ -run 'TestGetProjectWorkflow_IncludeTasks' -count=1 -v
  # 11/11 PASS, incl. new nil-caller case
go test ./internal/server/ -count=1   # ok (43.1s)
```

No tracked docs changed; not pushed / not swapped.
