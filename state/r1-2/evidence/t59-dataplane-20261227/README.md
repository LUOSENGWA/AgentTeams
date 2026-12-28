# T-59：controller 数据面 unreachable / 聚合 workflows 为空 — 根因与修复

- 分支：`feat/t59-dataplane-20261227`（base `hotfix/integration-round26-20261227` @ `37318a178`）
- 修复提交：见本目录上层 commit（`agentteams-service/internal/modules/task/handler_projects.go` + 回归测试）
- 日期：2026-12-28

## 现象

workbench 9.621 热装后，workbench 报告 controller 数据面 unreachable、聚合 workflows 为空（`projects_workflow` 聚合器快照 `workflows` 恒为空）。

## 根因

切流栈（`AGENTTEAMS_TASKFORGE_ROUTES_CUTOVER` + TaskForge 网关）上，`GET /api/v1/projects`
由网关转发到 service `GET /internal/v1/projects`（`listProjects` → `projectView`）。
`projectView` 只发 `project_uid` / `project_key` / `owner_team_id`，**没有 `project_id` 与 `team_id`**。

而 workbench `projects_workflow` 聚合器（`agentteams-qwenpaw-workbench/agentteams_connector/projects_workflow.py`）
按与旧前端 `fetchProjectSummaries` 对齐的 legacy `projectSummary` 契约取数：

- 去重/建键用 `p.get("project_id")`（缺失 → `if not pid: continue`，**每行被丢弃**）；
- 逐项目 `&team=` 查询用 `p.get("team_id")`（缺失 → 不带 team 参数）。

于是切流栈上项目名单恒为空 → 聚合器「空名单不轻信」守卫保留旧值（初始为空）→
`workflows` 恒为空，前端横幅报「Controller 未连通或无注册项目」。这是形状漂移，不是鉴权/健康探针问题
（健康探针 v1 audience 修复 #1811 已在 round26 内；Matrix 鉴权修复 `6ee03aa6d` 已在 round26 内）。

## 修复

`agentteams-service/internal/modules/task/handler_projects.go`：`projectView` 增加
`project_id`（= UID 别名）与 `team_id`（= `owner_team_id` 别名），`toProjectView` 填充。
纯增量、向后兼容（现有测试只断言键存在，不断言精确形状）。

## 验证

- 新增回归测试 `TestListProjectsEmitsLegacySummaryAliases`（`handler_acl_surfaces_test.go`）：
  system actor 列表响应含 `"project_id":"p-visible"` 与 `"team_id":"team-1"`。
- `agentteams-service`：`go test ./internal/modules/task/ -count=1` 全过；`go build ./...` / `go vet ./...` 干净。
- `agentteams-controller`：`go build ./...` 干净；`go vet ./internal/taskforge/ ./internal/server/` 干净；
  `go test ./internal/server/ -run 'Cutover|Gateway|Workflow'` 与 `./internal/taskforge/` 全过。

## 剩余项状态

- 本项修复后，聚合器可按 `project_id`/`team_id` 正常取数；live 复验需下一次换装（本任务不 push/不 swap）。
- 未改任何 tracked 文档；仅改 service 列表形状 + 新增测试 + 本证据。
