# T-68 F4 kine 门：AGENTTEAMS_KINE=off 消费点

- 分支：`feat/t68-kine-off-20261229`（base `hotfix/integration-round45-20261229` @ `6e6868c8c`；worktree `/tmp/t68-kine-wt`）
- 现状（改前）：`AGENTTEAMS_KINE` 在 Go 代码中无任何消费点；`startEmbedded`（`agentteams-controller/internal/app/app.go`）无条件调用 `store.StartKine`，随后起 `kube-apiserver`（etcd 后端即 kine）。
- 改动：`config.LoadConfig` 解析 `AGENTTEAMS_KINE`（空/on/true/1/yes=开，off/false/0/no=关，其余 panic）；`Config.KineEnabled`；`startEmbedded` 在 `StartKine` 之前检查：`off` 时 fail-fast 返回错误，不绑 2379、不起 apiserver/manager（embedded 无 kine 即无 CRD 后端）。DB-native 无 kine 启动路径仍属 T-70，不在本切片。
- 测试：`go build ./...` 0；`go vet ./internal/config/ ./internal/app/` 0；定向测试 `TestParseKineEnabled`、`TestLoadConfigKineEnabled`、`TestStartEmbeddedKineOffFailsBeforeStartingKine` 全过；`go test ./internal/config/ ./internal/app/` 全过。
- 隔离栈验证（真实二进制，临时数据目录）：`AGENTTEAMS_KINE=off` → exit 1，日志 `AGENTTEAMS_KINE=off: embedded mode requires kine…`，运行前后 `ss` 均无 2379/6443 监听；对照默认（on）→ 日志 `kine started`（`http://127.0.0.1:2379`），随后因沙箱无 `kube-apiserver` 二进制失败（与本门无关）。
- 未做：不改 tracked 文档；不 push、不 swap；未删 `StartKine`（T-70 范围）。
