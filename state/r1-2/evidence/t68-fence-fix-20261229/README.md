# T-68 F4 围栏修复（2026-12-29）

**分支**：`fix/t68-fence-20261229`（base `hotfix/integration-round51-20261229` @ `0a835933d`；worktree `/tmp/t68-fence-wt`，AT 仓 `SC/AgentTeams`）。**未 push / 未 swap live**；tracked 文档未改。

## 1. 根因 ②：worker 镜像 `mcp.acceptance` 缺失（集成丢失，非镜像构建问题）

`plugins/teamharness/mcp/server.py:32,71` 导入 `mcp.acceptance.gate`，但 round51
集成线在 `c812d4f85`（ATHP memory tools cherry-pick）带入了 dispatch 与
`TOOL_NAMES` 注册，却未带入 `mcp/acceptance/` 捆绑目录（该目录只存在于
`a4c76d95d` 等平行分支，`git merge-base --is-ancestor a4c76d95d HEAD` 为否）。
worker 启动即 `ModuleNotFoundError`，MCP 恒 inactive。HEAD 同时还缺
`TOOL_SCHEMAS["acceptance_gate"]` 与两份 `plugin.yaml` 的工具清单条目，
且 `server.py:36` 导入的 `mcp.lifecycle.approval` / `policy_effects`
同样被集成丢失（未接线的库模块，`server.approval` 可达性），导致
`import server` 在恢复 acceptance 后仍失败。

修复（`f557a7ead`）：从 `a4c76d95d` 原样恢复 `mcp/acceptance/`（gate.py +
R6 v2.2 捆绑脚本 + grounding）与 `test_acceptance_gate.py` 及 fixtures；
补 `TOOL_SCHEMAS["acceptance_gate"]` 与两份 `plugin.yaml` 条目；从
`32e79e319` / `d37be2c0e` 恢复 `lifecycle/approval.py` /
`lifecycle/policy_effects.py`（只依赖 HEAD 已有模块）。`agentteams-teamharness`
经 symlink 共享同一 `mcp/` 树，自动生效。

## 2. 根因 ③：`task.create` 围栏无通用恢复分支（代码缺陷，已修）

`agentteams-controller/internal/server/task_native_operation.go` 的
`begin` 恢复谓词只有 plan / complete / force_finish / amend / accept /
begin / submit 等特例，`create` 无分支：早期未确认的 create 留下
`state=unknown` 账本后，后续每次 `task.create`（同 source 的确定性
ledger key）都落到 `mode=verify`，Python 侧恒返回
`canonical_operation_requires_verification`。下游 `CreateTask` 本身对
确定性 `sourceMainTaskID` 幂等（已有任务返回 200），故 `unknown` 态
且「无该 source 的主任务，或仅有该 source 自注册的任务」时可证明无
重复副作用。

修复：新增 `retryCreate` 谓词（`saved.State=="unknown"` +
`saved.Action==scope.Action=="create"` + `TaskKey/TaskID/SourceEventID`
一致 + 无权威任务或权威任务 `id`/`originEventId` 与本次一致），
允许开新 operation；`started` 态与异源任务仍保留 verify 围栏。

## 3. 测试（本轮实跑）

- Go：`TestNativeUnknownCreateRecoversOnlyWhenNoEffectIsProvable` 3/3 PASS；
  `go test ./internal/server/ -run TestNative` PASS；
  `agentteams-controller` 与 `agentteams-service`：`go build ./...` +
  `go vet ./...` 均 rc=0。
- Python：`test_acceptance_gate.py` 24 passed；`test_task_canonical.py`
  27 passed；`test_memory_tools.py` 7 passed（合计定向 51 passed）。
- MCP Python 套件（`plugins/tests/teamharness/mcp/`，除 `tools/`）：
  410 passed，8 failed —— 该 8 项（task action enum / recoverable
  submission 持久化）与本次 diff 无关；base round51 上该套件连收集
  都失败（21 errors，缺失模块），属既有漂移，非本轮引入。

## 4. 未覆盖 / 处置

- ① 模型 503：配置问题（改用 `qwen3.5-4b-q8`），非代码，未改。
- ②/③ 修复需重建 worker/controller 镜像后才能在真实 5 链 e2e 复验
  （本轮未建镜像、未起栈、未 swap）；复验时 worker 应能
  `import server` 且 `task.create` 在 unknown 态可恢复。
