# T-69：真实引擎 `--kine=off --apply-cutover` 隔离栈重跑 — 2026-12-28

分支 `feat/t69-kineoff-rerun-20261227`（base `hotfix/integration-round26-20261227` @ `37318a178`，worktree `/tmp/t69-kineoff-wt`）。未 push、未 swap；未改 tracked 文档。根盘可用 82G（72%）。

## 结论：PASS（真实 Docker 引擎，非 stub）

隔离栈（网络 `t69-net`，前缀 `t69-`，宿主端口仅 `127.0.0.1:28090`）：`t69-seekdb`（`oceanbase/seekdb:latest`，预建 work/res/ops/cfg/mem/mfgraph 库）+ `t69-service` + `t69-controller`（`agentteams/agentteams-controller:all-useful-20261227x`，起始 `AGENTTEAMS_KINE=on`、无 cutover 标志、数据卷 `/tmp/t69-data:/data`）。DB 种子 1 行 `res.humans`（`t69-seed`）使分类落 `no-kine`（而非 fresh）。

```sh
bash install/agentteams-upgrade.sh migrate-auto \
  --controller-name t69-controller --service-container t69-service \
  --db-container t69-seekdb \
  --controller-image agentteams/agentteams-controller:all-useful-20261227x \
  --apply --yes --maintenance-ack --allow-gateway-down --timeout 600 \
  --skip-rooms --skip-corpus --kine=off --apply-cutover \
  --run-dir /tmp/t69-kineoff-apply4
# rc=0
```

- preflight/backup/export-skip/classify(no-kine)/import-skip/corpus-skip/room_acl-skip 全部 done；`step cutover: done … cutover applied: controller rebuilt … with the cutover env`；随后 verify 重跑 `health=true, verify_ok=true, differences=0`，`state.json` `status=done`、`cutover_satisfied/applied=true`。
- 重建后 `docker inspect t69-controller`：`AGENTTEAMS_KINE=off`、`AGENTTEAMS_RECONCILE_DRIVER_ENABLED=1`、全部 cutover 标志 true；`curl 127.0.0.1:28090/healthz` → `ok`。
- 诚实边界：本地镜像均已 R3b 退役 kine（无 apiserver/kine 文件），故 legacy/export 路径未触发（no-kine 路径）；`--allow-gateway-down` 因隔离栈无网关数据面（8080）而放行。前两轮因无 published ports / 无 mounts 被形状门拒绝、第三轮因网关门超时回滚，均已记录在 apply1–3 日志（未保留）；第四轮成功。
- 栈用后已销毁（`docker rm -f t69-*` + `docker network rm t69-net`）；live `r185-*` 未受影响。

## 代码与测试

- `go build ./...`（controller + service）：**PASS**；`go vet ./internal/app/... ./internal/config/... ./internal/server/...`：**PASS**。
- 定向：`go test ./internal/app/ -run TestKineOff -count=1 -v` **PASS**（`TestKineOffInitSteps`、`TestKineOffDriverDisabledFailsClosed`）；`go test ./internal/server/ -run 'Test.*[Kk]ineOff|Test.*KINE' -count=1` **PASS**。
- `bash install/tests/test-upgrade-auto-migration.sh`：**PASS**（38 scenarios，含 kine=off 准备与 apply-cutover 幂等）。

## 文件

`apply4.log`（成功轮完整日志）、`state.json`、`cutover.json`、`verify.json`、`classify.json`。密钥仅用 `t69-*` 占位值，未打印真实凭证。
