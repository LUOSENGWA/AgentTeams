# T-68 F4 5 链真实 LLM e2e（2026-12-29）

**分支**：`feat/t68-5chain-20261229`（base `hotfix/integration-round50-20261229` @ `94645b147`；worktree `/tmp/t68-5chain-wt`，AT 仓 `SC/AgentTeams`）。**未 push / 未 swap live**；tracked 文档未改；本轮无代码 delta（仅证据 + 隔离栈脚本）。

## 1. 代码门（本轮实跑）

- `agentteams-controller` 与 `agentteams-service`：`go build ./...` + `go vet ./...` 均 rc=0。
- d41/5 链定向 5/5 PASS：`TestMFGraphProxyUnavailableWhenModuleNotRunning`、`TestLoadItemsRejectsMalformedShapes`、`TestLoadItemsEARejectsMalformedShapes`、`TestRunRejectsUnknownFlag`、`TestVerifyReportDigestExcludesExportLocation`（verbose 逐项确认）。

## 2. 隔离栈（本轮实跑）

脚本 `scripts/deploy_5chain.py`（适配自 f4-exec 的 `deploy_f4.py`）：前缀 `t68c-`、网络 `t68c-net`（172.29.66.0/24）、宿主端口仅 127.0.0.1（24267/24201/24280/24281/24282/24290/24291/24893）；镜像 `agentteams/agentteams-{embedded,service}:t68-d41e2e2-20261229`（round50 可归因）。栈密钥全部重生成（0600 env 文件）；LLM 配置（provider/base_url/model/API key）仅在运行时只读继承 `r185-embedded` env 注入隔离容器（同 f4-exec 先例），**不打印、不落盘、不写入证据**。

- 健康门：matrix/gateway/controller/service `healthz` 均 200；`readyz` 503（`powercontext` 新栈缺口，与 f4-exec / t68-d41-real 同，非本轮引入）。
- 资源：worker `t68c-e2e-{leader,dev}`（qwenpaw）Ready；team `t68c-e2e-team` Active 1/1；Project `proj-b703449d-d0d5-4553-a086-1e2f9ea26ece`（active, dag）。

## 3. 5 链未跑通：三层阻塞（本轮实测，均有日志）

1. **模型后端 503**：live 默认 `qwen3.6-27b-fp8` 经 sat 网关 `agt llm-preflight` 三次均 HTTP 503 `provider service is unavailable`；`qwen3.5-4b-q8` 预检通过。改用 4b（manager + 两个 worker `agt update --model qwen3.5-4b-q8`）。
2. **worker 镜像缺陷**：`agentteams-harness-qwenpaw:t68-d41e2e2-20261229` 的 teamharness 插件启动即 `ModuleNotFoundError: No module named 'mcp.acceptance'`（`teamharness/mcp/server.py:32`），MCP `teamharness` 恒 `inactive`、任务工具不可用。改用 f4 已验证的 `allinone-20261227` worker 镜像后 `MCP client connected: teamharness`（embedded/service 仍为 round50 镜像）。
3. **原生操作围栏（未恢复）**：早期（MCP 未就绪 / 模型 503 期）发送的请求留下未确认的 `create` 操作；此后每次 `task.create` 均返回 `canonical_operation_requires_verification`（`mode=verify`，单 actor 账本 `control/task-native/<hash>.json`，`plugins/teamharness/mcp/common/task_canonical.py` + `agentteams-controller/internal/server/task_native_operation.go`）。`work.tasks` 计数恒 0、无任何任务被创建。代码中 `create` 无「无效果」通用恢复分支（仅 plan/complete/force_finish 等特例可重试）；第二个 Manager 绕行亦不可行（控制台端口 24288 与默认 Manager 冲突，容器 `Created` 失败）。**未手工编辑账本 / 未造任务状态**（围栏正是防未确认写入的机制，绕过它等于伪造验证）。

## 4. 剩余项状态

| 门项 | 状态 |
|---|---|
| 代码门 build/vet + d41/5 链定向 5/5 | ✅ PASS（本轮） |
| round50 可归因栈起 + healthz | ✅ 本轮（readyz 503 powercontext 缺口同前） |
| 5 链真实 LLM e2e（handoff→…→main_task_completed） | ❌ 未跑通：模型 503 → 4b；worker 镜像 `mcp.acceptance` 缺失 → 回退 allinone-20261227；随后 `create` 围栏无恢复路径（根因 3） |
| worker 镜像 `t68-d41e2e2` teamharness 可用性 | ❌ 缺 `mcp.acceptance`，需修复后重建 |
| d41 分阶段滚动（cutover） | ⏸ 未执行（不在本轮范围） |

**结论**：F4 第 12 项 5 链真实 LLM e2e 仍未全过；本轮把阻塞收敛为可复现的三个实测根因（模型后端 503、worker 镜像插件缺模块、create 围栏无通用恢复），其中前两项已在本栈内绕过，围栏为真实产品行为缺口。栈已 `teardown_5chain.py` 销毁（容器/卷/网络 0 残留；`r185-*` 未受影响）；`/tmp/t68c-manager` 内 root 属主文件无法非提权删除，残留宿主目录（无容器/卷/网络），已如实记录。未 push、未 swap、未改 tracked 文档。
