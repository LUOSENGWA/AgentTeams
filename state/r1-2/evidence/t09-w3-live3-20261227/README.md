# T-09 W3/D4/D5 活体（重试）证据 — 2026-12-28

- 分支：`feat/t09-w3-live3-20261227`（base `hotfix/integration-round17-20261227` @ `74580c718`）
- Worktree：`/tmp/t09-w3live3-wt`；AT 源码：`SC/AgentTeams`
- 新增：`agentteams-service/internal/modules/reme/manager_live_test.go`（唯一代码改动；未改 tracked 文档）

## 剩余项状态（地图 §2.2 第 22 项）

| 项 | 结论 | 说明 |
|---|---|---|
| W3 规范化（代理路径/查询保留、客户端令牌剥离、注入持久令牌） | ✅ 隔离栈通过 | `TestProxyNormalizesPathQueryAndInjectsDurableToken`（echo fake 进程 + 真实 `Manager`/`Proxy`） |
| G2 就绪门（2xx 带令牌 / 401+`ReMe` challenge） | ✅ 设计+隔离栈通过；真实 venv 待跑 | `probe` 语义由既有 `TestRotateTokenRunningAgentRestartsProcess` 覆盖；真实 venv 路径在 `TestLiveReMeVenvW3Gate`（本机 SKIP，见下） |
| G3 fail-closed（容量上限 / degraded） | ✅ 已有覆盖，未重测 | `TestActivateFailsClosedAtCapacity`、`proxy_test.go` degraded 分支（包全量通过） |
| W5 代理转发 | ✅ 隔离栈通过 | 同 W3 代理测试（含 bogus-only 令牌 401） |
| D4（持久行落账：轮换运行中进程重启） | ✅ 通过 | `TestRotateTokenRunningAgentRestartsProcess` + 活体门同路径（SKIP） |
| D5 / T-61 全局落账（版本门 CAS 往返；代际写不 bump 版本） | ✅ 通过 | `TestVersionGateRoundtripAndStaleCAS`、`TestGenerationWritesDoNotBumpVersion` |
| 版本门 / 往返 | ✅ 通过 | 上述两项；`go test ./internal/modules/reme/ -count=1` 全包通过 |

## 活体门（真实 ReMe venv，Python 3.12）— SKIP（诚实记录）

`TestLiveReMeVenvW3Gate` env-gated，默认跳过；本机无隔离栈：

- `python3 --version` = `Python 3.14.4`（非 3.12）；无 `/opt/reme-venv` / `bin/reme`。
- 验证跳过分支：`AGENTTEAMS_T09_LIVE_VENV=/opt/no-such-venv` → SKIP（可执行不存在）；
  `AGENTTEAMS_T09_LIVE_PYTHON3=/usr/bin/python3` → SKIP（解释器非 3.12）。
- 在隔离栈上运行：

```sh
AGENTTEAMS_T09_LIVE_VENV=/opt/reme-venv \
  go test ./internal/modules/reme/ -run TestLiveReMeVenvW3Gate -v -count=1
```

（`AGENTTEAMS_T09_LIVE_VENV` 可为 `bin/reme` 可执行或 venv 根；Python 3.12 检查
在 `liveVenv`，非 3.12 只跳过不误报通过。）

## 测试结果

```sh
cd agentteams-service
go build ./...          # PASS
go vet ./internal/modules/reme/...   # PASS
go test ./internal/modules/reme/ -count=1   # ok 0.923s（全包）
```

定向：`TestProxyNormalizesPathQueryAndInjectsDurableToken` /
`TestVersionGateRoundtripAndStaleCAS` / `TestGenerationWritesDoNotBumpVersion` /
`TestRotateTokenRunningAgentRestartsProcess` PASS；`TestLiveReMeVenvW3Gate` SKIP。

工具：`go version go1.27.5 linux/amd64`；宿主 `python3` 3.14.4（仅用于 fake 进程）。

未 push、未 swap。
