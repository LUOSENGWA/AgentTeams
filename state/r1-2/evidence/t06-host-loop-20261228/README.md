# T-06 宿主 agent loop 实现（20261228）

- 分支：`feat/t06-host-loop-20261228`（base `hotfix/integration-round30-20261228` @ `71cfa7d41`，worktree `/tmp/t06-loop-wt`）
- 地图 §2.2 第 25 项剩余：Phase 3 宿主入口已 live（`RunHost` + `JournalHandler` 默认），宿主 agent loop 本身未实现，仅留 `TurnHandler` 注入点。

## 现状

- `internal/innetwork/consumer.go`：`Consumer.PollOnce` 选中消息后调用 `TurnHandler`，handler 成功才标记 seen，失败则下一轮重试。
- Phase 3 `host.go`：`RunHost` 组装 `MatrixTimelineSource` + `Consumer`，默认 `JournalHandler` 只把选中 turn 写成 JSONL，不执行、不回帖。
- 无任何「执行 turn → 回帖」实现，`cmd/innetwork-host` 恒为 journal-only。

## 实现

新增 `agentteams-controller/internal/innetwork/loop.go`：

- `TurnExecutor` 接口（`RunTurn(ctx, Turn) (string, error)`）——宿主 agent 大脑的注入点；空回复 = 消费但不回帖。
- `MatrixSender`：用 agent 自有 access token 向 task room 发 `m.text`（`PUT /_matrix/client/v3/rooms/{room}/send/...`），与 `MatrixTimelineSource` 同源 outbound 模式，绝不用 controller/admin token。
- `LoopHandler(executor, sender)`：执行 turn → 回帖；executor/发送错误返回给 `Consumer`，触发 seen-set 重试语义。
- `CommandExecutor`：通用可插拔大脑——turn 以 JSON 写 stdin，stdout（trim）为回复；超时用进程组 kill（避免 shell 孙进程拖住管道）。
- `HandlerFromConfig` + `Config.ExecutorCmd` / `ExecutorTimeout`（env `INNETWORK_EXECUTOR_CMD` / `INNETWORK_EXECUTOR_TIMEOUT`，默认 5m）：设了命令即用 loop，未设保持 journal 默认。`cmd/innetwork-host` 据此选 handler。

## 验证

```
go build ./...                                   # agentteams-controller 全模块通过
go vet ./internal/innetwork/ ./cmd/innetwork-host/   # 通过
go test ./internal/innetwork/ -count=1           # ok（全包，含新增 loop_test.go 12 个用例）
```

覆盖：回帖路径/自有 token/内容、executor 错误不发送、空回复不发送、发送 500 报错、Consumer 端到端恰好分发+回帖一次（seen 去重）、CommandExecutor stdin JSON/stdout、stderr 错误、超时、空命令、HandlerFromConfig 选型。

## 未做

- 未改 tracked 文档；未 push / 未 swap。
- 真实 LLM agent 仍由宿主注入 `TurnExecutor`（`CommandExecutor` 为通用默认）；loop 的执行/回帖/重试契约已由本包实现并测试。
