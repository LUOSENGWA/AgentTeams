# Y-02 ACL identity/projection tail — L2 human task-create

Branch: `feat/y02-acl-identity-20261227` (base `hotfix/integration-round20-20261227` @ `f085d6629`)
Worktree: `/tmp/y02-acl-wt`

## Adjudication

The authorizer already granted `RoleHuman` `ActionCreate` on `task`
(`authorizeTaskForge`, `requireSameTeam`), but the protocol handler
`POST /api/v1/tasks` (`task_create.go`) re-gated to `RoleManager` /
`RoleTeamLeader` only, and `CoordinationHandler.resolve` rejected every
non-Manager/Leader handoff. **Decision: admit L2 humans
(`HumanPermissionLevel != 3`, not worker-scoped) as Manager-dispatch
intake triggers only.**

- Dispatch identity stays the Manager: `resolve` binds
  `Actor/ActorName/ActorRole` from the Manager CR (generic `manager` key),
  so source reads use the manager Matrix token, the deterministic
  `sourceMainTaskID`, the Manager/Leader room and the reply/completion
  route are unchanged, and Manager-vs-human creation of the same source
  event deduplicates to one task. The human remains the *requester*
  (`SourceRoute` / `task_origin.requester`).
- Team scope: the target Leader's owning Team must match
  `caller.Teams` / effective team name, checked in both
  `resolveTaskHandoff` (early 403) and `resolve` (defence in depth).
- L3 (worker-scoped, level 3) humans stay denied; `RoleAdmin` unchanged.

## Changes

- `agentteams-controller/internal/server/task_create.go`: gate + owning-team scope + Manager-room readiness for Human.
- `agentteams-controller/internal/server/coordination_handler.go`: admit `RoleHuman` in handoff `resolve`, Manager dispatch binding, team-scope reject.
- `agentteams-controller/internal/server/task_create_test.go`: `TestTaskCreateL2HumanUsesManagerDispatch`, `TestTaskCreateL2HumanDeniedOutsideAccessibleTeamsAndL3`.

## Verification (2026-12-28)

```
cd agentteams-controller
go build ./...   # exit 0
go vet ./...     # exit 0
go test ./internal/server/ -run 'TestTaskCreateL2Human|TestTaskCreate|TestLeader|TestCoordination' -count=1  # ok
go test ./internal/auth/ -run 'TestAuthorizeTaskForge|TestAuthorizer' -count=1  # ok
go test ./internal/server/ -count=1  # ok 45.2s
```

No tracked docs changed; not pushed, no swap.
