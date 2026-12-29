# T-68 F4 d41 分阶段滚动复跑（CR 先行，隔离栈）

**分支**：`feat/t68-d41-roll2-20261229`（base `hotfix/integration-round51-20261229` @ `0a835933d`；worktree `/tmp/t68-d41roll2-wt`，AT 仓 `SC/AgentTeams`）。**未 push / 未 swap live**；tracked 文档未改；本轮无代码 delta（仅证据）。

背景：round-58 `t68-d41-roll` 代码门 PASS，但因 /tmp ENOSPC 未执行隔离栈验证；现 /tmp 空闲 32G（45G tmpfs），本轮复跑隔离栈验证。

## 1. 代码门（本轮实跑）

- `agentteams-service` 与 `agentteams-controller`：`go build ./...` + `go vet ./...` 均 rc=0。
- d41/5 链定向 5/5 PASS：`TestMFGraphProxyUnavailableWhenModuleNotRunning`、`TestLoadItemsRejectsMalformedShapes`、`TestLoadItemsEARejectsMalformedShapes`、`TestRunRejectsUnknownFlag`、`TestVerifyReportDigestExcludesExportLocation`。
- kine 门：`TestStartEmbeddedKineOff*` + `TestParseKineEnabled`/`TestLoadConfigKineEnabled` PASS；`./internal/modules/task/` 全包 ok。

## 2. 可归因镜像（本轮构建，标签 `t68-d41roll2-20261229`）

| 镜像 | ID | 备注 |
|---|---|---|
| `agentteams/agentteams-controller` | `fa8adf19b3b4` | `make VERSION=t68-d41roll2-20261229 build-embedded`，RC=0 |
| `agentteams/agentteams-embedded` | `9c70972a525b` | 同上，RC=0 |
| `agentteams/agentteams-service` | `065b063d0fb7` | `docker build -f agentteams-service/Dockerfile`（context `agentteams-service/`），RC=0 |

## 3. 隔离栈分阶段滚动（CR 先行，本轮实跑，仅 loopback）

网络 `t68d41roll2-net`，宿主端口仅 `127.0.0.1`（embedded `25080/25081/25001/25167/25890/25891`、seekdb `25168`、service `25082`）；凭据均为 `t68d41roll2-*` 占位值。

1. **CR 先行（embedded）**：先起 embedded（默认 KINE=on），`agentteams-controller entered RUNNING`，`25081/healthz` → 200，`25080/dashboard` → 200，`25080/api` → 200。
2. **第二阶段（seekdb + service）**：预建 `work/res/ops/cfg/mem/mfgraph/powercontext` 库后起 service（`AGENTTEAMS_SERVICE_ENABLED=true` + `AGENTTEAMS_SERVICE_MFGRAPH_ENABLED=true`），迁移自动应用，`25082/healthz` → 200；service 日志 `1054|1146` 计数 0。
3. **KINE=off fail-closed**：独立容器 `AGENTTEAMS_KINE=off`，`26081/healthz` 不通，controller 退出循环，日志 `failed to initialize: controller-manager: AGENTTEAMS_KINE=off: embedded mode requires kine as the kube-apiserver etcd backend; refusing to start without a CRD backend`。
4. **MFGraph 真实引擎**：`AGENTTEAMS_SERVICE_MFGRAPH_ENABLED=true` 下无 bundle 日志 `mfgraph module enabled but no active bundle is installed`；claims 签名请求 `GET /internal/v1/mfgraph/workspaces/ws1` → **503 `module_unavailable`**；无鉴权 → 401。
5. **容器内二进制**：`agentteams-import -dry-run -teams /dev/null` → rc=1；`agentteams-verify -export-dir /tmp/nonexistent-xyz` → rc=2（`read manifest.json: no such file or directory`）。
6. 栈用后 `docker rm -f t68d41roll2-*` + `docker network rm t68d41roll2-net` 销毁；live `r185-*` 未受影响（复查仍 Up）。

## 4. 剩余项状态

| 门项 | 状态 |
|---|---|
| 代码门 + kine 门 | ✅ PASS（本轮） |
| 可归因镜像（controller/embedded/service） | ✅ 本轮构建 |
| 隔离栈分阶段滚动（CR 先行 + 6 项烟验适配） | ✅ 本轮实跑 |
| KINE=off fail-closed | ✅ 本轮隔离验证 |
| MFGraph 代理 503 / 无鉴权 401 | ✅ 本轮真实引擎 |
| worker（qwenpaw）镜像 / 5 链真实 LLM e2e | ⏸ 未执行：无 worker 镜像构建（本轮未建）；隔离 AI 网关凭据缺失，live 网关共享禁止复用 |
| d41 cutover `--kine=off --apply-cutover` 滚动 | ⏸ 未执行：发布窗口级操作，需 worker/网关就绪 + 窗口；本轮仅验证 CR 先行启动顺序与 KINE 门 |

**结论**：round51 的 d41 分阶段滚动（CR 先行）在隔离栈上完成复跑验证：代码门、kine 门、两阶段启动顺序、MFGraph 503 与 6 项烟验适配全部通过。真实 LLM 5 链与 cutover 滚动仍受 worker 镜像 + 隔离 LLM 凭据 + 发布窗口阻塞，F4 第 12 项未全过。未 push、未 swap、未改 tracked 文档。

## 文件

`stack-ps.txt`、`embedded.log`、`service.log`（容器日志尾部）、`images.txt`（可归因镜像 ID）。
