# T-57：真实 worker turn 采集链路 — 2026-12-28

分支 `feat/t57-real-turn-20261227`（base `hotfix/integration-round20-20261227` @ `f085d6629`，worktree `/tmp/t57-realturn-wt`）。未 push、未 swap；未改 tracked 文档。

## 结论

- **真实 worker turn → collector 接收与 transform：PASS**。真实 QwenPaw worker（`QwenPawAgent` ReAct 循环 + 真实文件工具，两轮 turn，文件写入验证通过）发出的原生 OTLP span 经 collector（仓库 `examples/observability/collector.yaml` 的 `transform/native-identity` + `native-kinds`）处理后，debug 出口显示 `langfuse.user.id=t57rt-w1`、`langfuse.trace.tags` 含 `agentteams`/`worker-turn`/`task:full-session-acceptance`/`team:tracing-team`/`room:!full-session:at-demo`/`project:tracing-acceptance`，observation 类型分布为 generation 17 / tool 16 / agent 4 / span 50，含 2 个 `worker.turn` 根 span。
- **真实 worker span → Langfuse 入库与读回：PASS**。worker 原始 OTLP 批次（424983 字节 protobuf，未重编码）转发至 Langfuse 后，legacy 读 API 返回 2 条 trace（`name: t57rt-w1 / turn`，`userId: t57rt-w1`，tags 与上一致），单条 trace 有 67 个 observations（GENERATION 10 / TOOL 10 / SPAN 30），含真实 `chat` generation（模型 `t57rt-stub`，usage 100/20/120）与 `read_file`/`write_file` 工具。
- **collector → Langfuse 出口：环境阻断（未验证）**。本沙箱 `otel/opentelemetry-collector-contrib:0.120.0` 的 `otlphttp` exporter 在多种配置变体（`headers` / `auth` extension / 禁用重试与队列 / root 用户 / fake 端点捕获）下均静默不发（receiver 返回 200、debug exporter 收到 span、exporter 无错误日志、无任何连接到达），而直连 Langfuse 的 OTLP 注入（JSON 与 protobuf）均正常。因此本轮以“worker 原始批次直发 Langfuse”证明 worker 发射与 Langfuse 入库/读回；**collector 出口本身仍待在可发包环境复验**，不升级该子项。

## 诚实边界：模型为本地 stub

本环境无可用 LLM 凭证/模型网关，故 `full_session_demo.py` 的模型调用指向本地确定性 stub（`DEMO_LLM_BASE_URL=http://127.0.0.1:18099/v1`，脚本按对话中工具结果脚本化返回工具调用/文本）。**worker 运行时、ReAct 循环、文件工具执行、at_telemetry 埋点、OTLP 线缆编码均为真实**；仅 LLM 推理被 stub 替代。stub 不产生任何 span。

## 隔离栈（前缀 `t57rt-`，26xxx 端口）

- Langfuse v4 `dual` 模式（`LANGFUSE_MIGRATION_V4_WRITE_MODE=dual`，`CLICKHOUSE_MIGRATION_URL=clickhouse://…:9000`，`CLICKHOUSE_CLUSTER_ENABLED=false`，minio `langfuse` 桶预建，`LANGFUSE_S3_EVENT_UPLOAD_REGION=us-east-1`），web `26400`、worker `26430`、clickhouse/postgres/redis/minio。
- collector `t57rt-collector`（`otel/opentelemetry-collector-contrib:0.120.0`，`26418`），配置为仓库 `examples/observability/collector.yaml`（另加 `debug` 出口用于 transform 验证）。
- worker：`agentteams/agentteams-harness-qwenpaw:allinone-20261227`（`--network host`），`AGENTTEAMS_OTEL_ENABLED=true`、`AGENTTEAMS_OTEL_RUNTIME=qwenpaw`、`AGENTTEAMS_WORKER_NAME=t57rt-w1`、`OTEL_EXPORTER_OTLP_ENDPOINT=http://127.0.0.1:26418`（collector 轮）/ `http://127.0.0.1:4319`（replay 轮）。
- live `r185-*` 与共享 `langfuse-deploy-*` 未受影响（未写共享实例；销毁前后 `22081/healthz` 未动）。

## 代码与测试

- `go build ./...`（controller + service）：**PASS**；`go vet ./internal/server/... ./internal/observability/... ./internal/resourcereader/...`：**PASS**。
- 定向测试 `go test ./internal/server/ -run 'TestTraceReadbackWithoutCRClient|TestTraceWorkersWithoutCRClient|TestLangfuse|TestTracing|TestObservability|TestTrace' -count=1`：**PASS**（11.1s）。

## 文件

`worker2.log`（worker→collector 轮输出）、`worker3.log`（worker→replay→Langfuse 轮输出）、`replay.log`（批次转发记录）、`traces.json`（Langfuse 读回原始响应）。密钥只存 `/tmp/t57rt/secrets.env`（mode-600），未打印。
