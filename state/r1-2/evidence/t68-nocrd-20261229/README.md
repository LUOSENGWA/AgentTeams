# T-68 G2 无 CRD 写验证（KINE=off 隔离栈）

- 分支：`feat/t68-nocrd-20261229`（base `hotfix/integration-round46-20261229` @ `6918206df`；worktree `/tmp/t68-nocrd-wt`）
- 地图 §2.2 第 12 项（T-68 G2 行为等价/无 CRD 写）剩余推进；未 push、未 swap live；tracked 文档未改。

## 1. 现状（只读实测）

- live `r185-embedded`（`all-useful-20261229d`，Up 22m）仍有 `kube-apiserver --etcd-servers=http://127.0.0.1:2379 --secure-port 6443` 与 `127.0.0.1:2379`、`127.0.0.1:6443` 监听（`docker exec r185-embedded ss/ps`）——即 live 仍为 `AGENTTEAMS_KINE` 未设（默认开），CRD 后端仍活。本轮不改 live，只在隔离栈验证 off 侧。
- 调用链审计（`agentteams-controller/internal`，非测试代码）：`store.StartKine` 与 `apiserver.Start` 的唯一调用点均在 `app.startEmbedded`（`app.go:917,926`）；`registerCRDs`（唯一 CRD Create/Update 写点）的唯一调用点在 `apiserver.Start`（`embedded.go:150`）。`startEmbedded` 在 `StartKine` 之前检查 `KineEnabled`（r46 `6918206df` 门），且 `app.New()` 首个 init 步失败即中止——故 `KINE=off` 时 kine、kube-apiserver、CRD 注册、manager/HTTP 均不启动，无 CRD 写。

## 2. 代码推进（本轮，测试-only）

`agentteams-controller/internal/app/kine_gate_test.go` 新增 2 个回归测试，钉死“无 CRD 写”而非仅“报错”：

- `TestStartEmbeddedKineOffBindsNoListeners`：门拦截后 `127.0.0.1:2379` 与 `127.0.0.1:6443` 均可重新 bind（证明未绑监听）。
- `TestStartEmbeddedKineOffDoesNotTouchCRDDir`：`CRDDir` 哨兵文件内容/条目数不变（证明未读 CRD 目录，`registerCRDs` 未执行）。

## 3. 验证

- 定向测试：`go test ./internal/app/ -run 'TestStartEmbeddedKineOff|TestParseKineEnabled|TestLoadConfigKineEnabled'`（config 包）全过；`go test ./internal/app/ ./internal/config/ -count=1` 全过。
- `go build ./...` rc=0；`go vet ./internal/app/ ./internal/config/ ./internal/apiserver/` rc=0。
- 隔离栈真实二进制（临时数据目录，`AGENTTEAMS_MATRIX_APPSERVICE_ENABLED=false`）：
  - `AGENTTEAMS_KINE=off`：exit 1，`failed to initialize: controller-manager: AGENTTEAMS_KINE=off: embedded mode requires kine…`；运行前后 `ss` 均无 `2379/6443` 监听；日志无 `kine started` / `CRD registered`。
  - 对照默认（on）：日志 `kine started`（`http://127.0.0.1:2379`）后因沙箱无 `kube-apiserver` 二进制失败（与本门无关）。

## 4. 剩余项状态

| 项 | 状态 |
|---|---|
| KINE=off 隔离栈无 2379/6443 监听、无 CRD 写 | ✅ 本轮测试 + 真实二进制实测 |
| live `r185-embedded` 仍监听 2379/6443 | ⚠️ 未改：live 默认 KINE 开，属预期；无 CRD 写需 DB-native 启动路径（T-70），不在本切片 |
| G2 行为等价门整体 | ❌ 未全过：KINE=off 侧已验证无 CRD 写；DB-native 启动面（T-70）未做，行为等价对拍仍待 T-70 |
