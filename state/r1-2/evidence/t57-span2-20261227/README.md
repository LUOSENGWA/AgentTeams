# T-57：合成 OTLP span 验证（span2）— 2026-12-28

分支 `feat/t57-span2-20261227`（base `hotfix/integration-round19-20261227` @ `c6e36b813`，worktree `/tmp/t57-span2-wt`）。未 push、未 swap；未改 tracked 文档。

## 结论

- **合成 OTLP span：PASS**。将 `feat/t57-otlp-span-20261227` @ `1410022cf` 的 `tests/test_otlp_synthetic_span.py` 移植到 round19 基线（`shared/lib/telemetry` 与相关测试在 round18→round19 间无 diff，cherry-pick 干净）。经生产路径 `IdentityProcessor + SanitizingExporter(OTLPSpanExporter)` 以 OTLP/HTTP `application/x-protobuf` 发往本地接收器，服务端解码 `ExportTraceServiceRequest` 校验：`worker.turn` 根 span + `tool.lookup` 子 span 同 trace、父子 span_id 关联、trace/span id 非零、resource 与 `agentteams.*` / `langfuse.*` 身份属性、`langfuse.trace.name/tags`、会话 id；密钥属性与输入中的合成密钥经线缆脱敏为 `[REDACTED]`；`AGENTTEAMS_OTEL_CAPTURE_CONTENT=false` 时内容属性被剥离而身份属性保留。
- **真实 worker turn 采集链路：仍未验证**（本轮仅合成 span，未驱动真实 Worker → Collector → Langfuse 链路）。`trace` 状态不升级；本证据只证明 SDK → OTLP/HTTP 线缆编码与脱敏/身份字段，不证明 Collector/Langfuse 接收或 Dashboard 读回。

## 测试

Python 环境：复用隔离 venv `/tmp/t57-span-venv`（`opentelemetry-sdk==1.45.2`、`opentelemetry-exporter-otlp-proto-http==1.45.2`、`pytest`，另装 `wrapt`）。

```text
pytest tests/test_otlp_synthetic_span.py tests/test_worker_telemetry.py -v   4 passed
pytest tests/test_worker_full_telemetry.py -q                                32 passed
```

Go（`agentteams-controller` 与 `agentteams-service`）：

```text
go build ./...                          PASS（两模块）
go vet ./internal/server/... ./internal/observability/... ./internal/athpext/...  PASS
go test ./internal/server/ -run 'TestTrace|TestTracing|TestObservability|TestLiveReadbacks|TestKineOff|TestLangfuse' -count=1  PASS (11.172s)
```

## 剩余项

- 真实 worker turn → OTLP Collector → Langfuse 采集链路仍待验证（需新镜像/隔离栈驱动真实任务并回读）。
- 本轮新增测试仅本地接收器，无外部网络、Collector、Langfuse 或模型调用。
