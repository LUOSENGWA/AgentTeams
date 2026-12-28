# T-56 task_files 权威 + 停 TH 直写（task-127）

- 分支：`feat/t56-taskfiles-20261227`（base `hotfix/integration-round21-20261227` @ `108b348c5`），worktree `/tmp/t56-taskfiles-wt`
- 日期：2026-12-28

## 现状查证

- 已拍板 A 已落地：`task_files` 为任务级权威（`PublishTaskFile` 提交索引后
  `projectTaskFileArtifact` 投影到 service `task_artifacts`，`51abe23b8`）；
  TH 发布路径已改写为 `POST /api/v1/tasks/{id}/files`（`f5aa80e49`，
  `plugins/teamharness/mcp/artifact/publish.py::_publish_task_file`）。
- 剩余直写入口：公开网关仍转发 `POST /api/v1/tasks/{id}/artifacts` →
  `/internal/v1/tasks/{id}/artifacts`（`agentteams-controller/internal/taskforge/gateway.go`
  + `taskforge_gateway_routes.go` 的 authz 注册）。任何已认证调用者（含 TH）
  仍可绕过 `task_files` 权威直写 `task_artifacts`。

## 本次改动（收口公开写路径）

- 删除网关 `POST /api/v1/tasks/{id}/artifacts` 转发与对应 authz 注册；
  GET 读面保留。`task_artifacts` 仅剩控制器内部写者直调
  `/internal/v1/tasks/{id}/artifacts`：`task_file_projection.go`（task_files
  投影）与 `taskforge_complete_artifacts.go`（完成时已接受子任务投影），
  均未改动。
- 新增钉死测试：
  `TestGatewayNoPublicArtifactWrite`（taskforge 包：POST→405 不转发，GET→200）、
  `TestTaskForgeGatewayArtifactWriteClosed`（server 包：POST→405 且上游未触达，
  GET→200 转发）。

## 验证

- `go build ./...`（agentteams-controller）：通过
- `go vet ./internal/taskforge/ ./internal/server/`：通过
- 定向：`TestGatewayNoPublicArtifactWrite`、`TestTaskForgeGatewayArtifactWriteClosed`、
  `TestProjectTaskFileArtifact*`、`TestCompleteWithAcceptedArtifacts*`、完整
  `internal/taskforge` 包、`internal/server` 完整包（46.9s）：通过
- TH Python 定向测试未跑：本机 `.pytest-venv` 的 `python3.14` 缺失
  （`/usr/bin/python3.14: not found`），且本次改动不涉及 Python 代码。

未改 tracked 文档；未 push / 未 swap。
