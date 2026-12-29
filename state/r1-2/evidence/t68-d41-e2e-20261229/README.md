# T-68 F4 d41/5 链 e2e（2026-12-29）

**分支**：`feat/t68-d41-e2e-20261229` @ `0ad0a843e`（base `hotfix/integration-round47-20261229` @ `0ad0a843e`；worktree `/tmp/t68-d41e2e-wt`，AT 仓 `SC/AgentTeams`）。**未 push / 未 swap live**；tracked 文档未改；本轮无代码 delta（HEAD 即基线，d41/5 链门测试已在 `6e6868c8c` 入线）。

## 1. 本轮实跑（代码级，worktree 干净）

- `agentteams-service` 与 `agentteams-controller`：`go build ./...` + `go vet ./...` 均 rc=0。
- d41/5 链定向（`6e6868c8c` 新增 5 项）：`TestMFGraphProxyUnavailableWhenModuleNotRunning`、`TestLoadItemsRejectsMalformedShapes`、`TestLoadItemsEARejectsMalformedShapes`、`TestRunRejectsUnknownFlag`、`TestVerifyReportDigestExcludesExportLocation` → 5/5 PASS；5 包全量 `go test -count=1 ./cmd/agentteams-service/ ./cmd/agentteams-import/ ./cmd/agentteams-ea-import/ ./cmd/agentteams-verify/ ./internal/modules/resources/` → ok。
- r47 kine 门（分阶段滚动前置）：`TestStartEmbeddedKineOff*`（3 项）+ `TestParseKineEnabled`/`TestLoadConfigKineEnabled` → PASS。
- 隔离栈前置只读核查：无 `f4-*`/`d41-*` 容器；端口 24080/24081/24082/24167/24893 空闲。

## 2. 隔离栈真实引擎 e2e：未执行（阻塞如实记录）

- 无 r47 构建镜像：本地 `all-useful-*` 最新为 `20261229e`（service 3 小时前、embedded/controller 10 分钟前构建，`docker inspect` 无来源标签，无法归因到 r47；且 r185 正在运行该镜像、刚被并行任务换版）；`20261227e` 早于 kine 门与 d41/5 链门。用旧/未归因镜像跑 5 链不能宣称验证 r47。
- 从 r47 现场构建 embedded（3.9GB）+ service + harness worker 镜像并起隔离栈（seekdb/rustfs/真实 LLM 派发）属发布窗口级工作，且 live 并行换版中，本任务不 swap、不抢窗口。故 **d41 分阶段滚动（CR 先行）与 5 链真实 LLM e2e 未在本轮执行**，不以 `f4-exec-20261227`（`all-useful-20261227e`）旧 PASS 替代。

## 3. 剩余项状态

| 门项 | 状态 |
|---|---|
| d41/5 链代码门（MFGraph 503 / verify 摘要去重 / import 畸形输入 / verify 退出码） | ✅ 定向 + 全包 PASS（本轮） |
| kine 门（KINE=off 无监听/不写 CRDDir） | ✅ PASS（本轮） |
| d41 分阶段滚动（CR 先行） | ⏸ 需 r47 镜像构建 + 发布窗口（本轮未做） |
| 5 链真实引擎 e2e（handoff→…→main_task_completed） | ⏸ 需 r47 隔离栈（本轮未做；上轮 12-27 PASS 为旧镜像） |
| MFGraph 11/11 隔离栈 | ⏸ 需 r47 隔离栈（代理 503 代码门已过） |
| G2 无 CRD 写 / 行为等价 | ⏸ 需 T-67/T-70（kine 门已入线，live 仍在用 20261229e） |

**结论**：r47 代码级 d41/5 链门全绿；真实引擎 e2e（分阶段滚动 + 5 链）仍待 r47 镜像 + 窗口，F4 第 12 项未全过。未 push、未 swap、未改 tracked 文档。
