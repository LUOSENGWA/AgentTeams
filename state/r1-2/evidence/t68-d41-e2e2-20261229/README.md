# T-68 F4 d41/5 链 e2e2（2026-12-29）

**分支**：`feat/t68-d41-e2e2-20261229`（base `hotfix/integration-round49-20261229` @ `6ec97a01c`；worktree `/tmp/t68-d41e2e2-wt`，AT 仓 `SC/AgentTeams`）。**未 push / 未 swap live**；tracked 文档未改；本轮无代码 delta（仅证据）。

## 1. worker 子模块缺失修复（本轮实跑）

基线 pin：`worker 0e39e06e17ded690351b3ba32d3da3fccba9fa7d`、`qwenpaw 6a7c3556e7248a7778eece5cba6296ed2db1ad86`。

- `git submodule update --init -- worker qwenpaw`：worker 成功 checkout 到 pin；qwenpaw 上游 `upload-pack: not our ref 6a7c355…`（上游缺失，与上轮一致），回落到 `heads/main 60acaf7`，`plugin.py` 缺失。
- 修复：pinned 对象在本地 `.git/modules/qwenpaw` 对象库中存在（`cat-file -t` = commit），从本地对象库 fetch 后离线 checkout：`git -C qwenpaw fetch <主仓 .git/modules/qwenpaw> 6a7c355…`（rc=0），`checkout --detach 6a7c355…`。worker 误清理后 `reset --hard HEAD` 恢复。
- 结果：`git submodule status` 干净：`worker 0e39e06…`、`qwenpaw 6a7c355…` 均与基线 pin 一致，`qwenpaw/adapters/teamharness/plugin.py` 存在。**未改上游、未改 pin、未联网 fetch 上游。**

## 2. 代码门（本轮实跑）

- `agentteams-controller` 与 `agentteams-service`：`go build ./...` + `go vet ./...` 均 rc=0。
- d41/5 链定向 5/5 PASS：`TestMFGraphProxyUnavailableWhenModuleNotRunning`、`TestLoadItemsRejectsMalformedShapes`、`TestLoadItemsEARejectsMalformedShapes`、`TestRunRejectsUnknownFlag`、`TestVerifyReportDigestExcludesExportLocation`。

## 3. 可归因镜像（本轮构建，标签 `t68-d41e2e2-20261229`）

| 镜像 | ID | 备注 |
|---|---|---|
| `agentteams/agentteams-controller` | `bbfa2bdb2e6f` | `make build-agentteams-controller`，RC=0 |
| `agentteams/agentteams-embedded` | `7a02bdfb73de` | `make build-embedded`，RC=0 |
| `agentteams/agentteams-service` | `4fd4bfe4ceca` | `docker build -f agentteams-service/Dockerfile`（context `agentteams-service/`），RC=0 |
| `agentteams/agentteams-harness-qwenpaw` | `a165bcfa3c40` | `make build-qwenpaw-worker`（PATH 用 `/tmp/ruby-shim` docker ruby:3.3），RC=0；**上轮缺失的 worker 镜像本轮构建成功** |

## 4. 隔离栈真实引擎检查（本轮实跑，仅 loopback）

- `AGENTTEAMS_KINE=off` + 占位 `AGENTTEAMS_MATRIX_APPSERVICE_{AS,HS}_TOKEN`：controller 拒绝启动，日志 `failed to initialize: controller-manager: AGENTTEAMS_KINE=off: embedded mode requires kine as the kube-apiserver etcd backend; refusing to start without a CRD backend`；`127.0.0.1:25081/healthz` 不通（fail-closed，与代码门一致）。
- 默认（KINE on）：`127.0.0.1:25081/healthz` → 200（第 2 次探测）。容器用后 `docker rm -f` 销毁，live `r185-*` 未受影响。

## 5. 剩余项状态

| 门项 | 状态 |
|---|---|
| worker 子模块缺失（qwenpaw pin 上游 `not our ref`） | ✅ 本轮修复：本地对象库离线 fetch + pin checkout，worker 镜像构建成功 |
| d41/5 链代码门 | ✅ PASS（本轮） |
| 可归因镜像（controller/embedded/service/qwenpaw worker） | ✅ 本轮构建 |
| KINE 门 / CR 先行 fail-closed | ✅ 本轮隔离验证 |
| d41 分阶段滚动（cutover `--kine=off --apply-cutover`） | ⏸ 未执行：发布窗口级操作，需 seekdb/service 全栈 + 窗口；本轮仅验证 KINE 门与 embedded 启动顺序 |
| 5 链真实 LLM e2e（handoff→…→main_task_completed） | ⏸ 未执行：环境无 `AGENTTEAMS_LLM_API_KEY` / 隔离 AI 网关凭据；live 网关共享，禁止复用 live 凭据。worker 镜像 blocker 已消除，剩余 blocker 收敛为隔离 LLM 凭据 + 窗口 |

**结论**：worker 子模块缺失已修复（离线 pin），四镜像可归因构建，代码门与 KINE 门通过；5 链真实 LLM e2e 与 cutover 滚动仍待隔离 LLM 凭据与发布窗口，F4 第 12 项未全过。未 push、未 swap、未改 tracked 文档。
