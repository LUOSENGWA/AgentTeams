# T-68 F4 d41/5 链真实引擎 e2e（2026-12-29）

**分支**：`feat/t68-d41-real-20261229`（base `hotfix/integration-round48-20261229` @ `601cced8f`；worktree `/tmp/t68-d41real-wt`，AT 仓 `SC/AgentTeams`）。**未 push / 未 swap live**；tracked 文档未改；本轮无代码 delta（仅证据）。

## 1. 代码门（本轮实跑）

- `agentteams-controller` 与 `agentteams-service`：`go build ./...` + `go vet ./...` 均 rc=0。
- d41/5 链定向 5/5 PASS：`TestMFGraphProxyUnavailableWhenModuleNotRunning`、`TestLoadItemsRejectsMalformedShapes`、`TestLoadItemsEARejectsMalformedShapes`、`TestRunRejectsUnknownFlag`、`TestVerifyReportDigestExcludesExportLocation`。
- kine 门 PASS：`TestStartEmbeddedKineOff*`（3 项）+ `TestParseKineEnabled`/`TestLoadConfigKineEnabled`。

## 2. 可归因镜像（本轮构建，标签 `t68-d41real-20261229`）

| 镜像 | ID | 备注 |
|---|---|---|
| `agentteams/agentteams-controller:t68-d41real-20261229` | `83ca55dcd0e7` | `make VERSION=… build-embedded`，RC=0 |
| `agentteams/agentteams-embedded:t68-d41real-20261229` | `30a3dcbdce38` | 同上，RC=0 |
| `agentteams/agentteams-service:t68-d41real-20261229` | `bff476410860` | `docker build -f agentteams-service/Dockerfile`，RC=0；Go 层全命中缓存（d41 提交仅改测试文件，非测试代码与 04:15 构建字节相同） |

worker（qwenpaw）镜像**未构建**：`make build-qwenpaw-worker` 在 `qwenpaw/adapters/teamharness/plugin.py` 规则 fetch 子模块提交 `6a7c3556e7248a7778eece5cba6296ed2db1ad86` 失败（`upload-pack: not our ref`，上游已不存在）；`git submodule update --init qwenpaw` 同样失败。见 §4。

## 3. 隔离栈真实引擎验证（本轮实跑，非 stub）

网络 `t68d41real-net`，宿主端口仅 `127.0.0.1`：embedded `24080/24081/24001/24167/24890/24891`、seekdb `24168`、service `24082`；凭据均为 `t68d41real-*` 占位值。

- **分阶段滚动 / CR 先行**：先起 embedded（默认 KINE=on，`agentteams.db` CRD 后端初始化，controller RUNNING，`24081/healthz` → 200），再起 seekdb（预建 work/res/ops/cfg/mem/mfgraph/powercontext 库）与 service（迁移自动应用，`24082/healthz` → 200）。另实测 `AGENTTEAMS_KINE=off` 在 embedded 模式 fail-closed：`embedded mode requires kine as the kube-apiserver etcd backend; refusing to start`（门行为与代码门一致）。
- **MFGraph 代理 503（真实引擎）**：MFGraph 模块无 bundle 未运行（日志 `mfgraph module enabled but no active bundle is installed`）；以 claims 签名（HMAC-SHA256，`t68d41real-claims-secret`）请求 `GET /internal/v1/mfgraph/workspaces/ws1` → **503 `{"error":{"code":"module_unavailable","message":"module is not healthy"}}`**。无鉴权 → 401。
- **容器内二进制**：`agentteams-import -dry-run -teams bad.json`（非 JSON）→ rc=1 `is not a JSON object or array`；`agentteams-verify -export-dir /tmp/nonexistent-xyz` → rc=2 `read manifest.json: no such file or directory`。

## 4. 剩余项状态

| 门项 | 状态 |
|---|---|
| d41/5 链代码门 + kine 门 | ✅ PASS（本轮） |
| 可归因镜像（controller/embedded/service） | ✅ 本轮构建 |
| 隔离栈真实引擎：CR 先行 + MFGraph 503 + import/verify 二进制 | ✅ 本轮实跑 |
| worker（qwenpaw）镜像 | ❌ 子模块提交上游缺失，构建失败（`not our ref`） |
| 5 链真实 LLM e2e（handoff→…→main_task_completed） | ⏸ 未执行：无 worker 镜像；隔离 worker 需 AI 网关凭据（live 网关共享，禁止复用 live 凭据）；live 正在换版，不抢窗口 |
| d41 分阶段滚动（cutover `--kine=off --apply-cutover`） | ⏸ 未执行：需 worker/网关就绪的发布窗口；本轮仅验证 CR 先行启动顺序与 KINE=off fail-closed |

**结论**：round48 的 d41/5 链代码门与隔离栈非 LLM 真实引擎验证已过；真实 LLM 5 链与 cutover 滚动仍受 worker 子模块缺失 + 网关凭据隔离阻塞，F4 第 12 项未全过。栈用后已销毁（`docker rm -f t68d41real-*` + `docker network rm t68d41real-net`），live `r185-*` 未受影响。未 push、未 swap、未改 tracked 文档。

## 文件

`service.log`、`embedded.log`（容器日志尾部）、`stack-ps.txt`（运行态快照）。
