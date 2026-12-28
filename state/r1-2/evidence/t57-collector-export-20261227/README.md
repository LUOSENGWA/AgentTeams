# T-57：collector `otlphttp` 出口静默丢包根因 — 2026-12-28

分支 `feat/t57-collector-export-20261227`（base `hotfix/integration-round22-20261227` @ `1e1156be0`，worktree `/tmp/t57-colexport-wt`）。未 push、未 swap；未改 tracked 文档。

## 根因

`examples/observability/collector.yaml` 的 `otlphttp/langfuse` exporter 使用 `file_storage` 后台持久队列（`sending_queue.storage: file_storage`，目录 `/var/lib/otelcol`）。`otel/opentelemetry-collector-contrib:0.120.0` 镜像以 uid `10001` 运行，而 `compose.yaml` 为该目录挂载的 `collector` 命名卷（`external: true`）在全新创建时由 Docker daemon 以 root 属主初始化。collector 因此在启动阶段即以

```
Failed to start component {"error": "open /var/lib/otelcol/exporter_otlphttp_langfuse_traces: permission denied", "type": "Exporter", "id": "otlphttp/langfuse"}
Error: cannot start pipelines: open /var/lib/otelcol/exporter_otlphttp_langfuse_traces: permission denied
```

退出并进入 `restart: unless-stopped` 重启循环，4318 接收端从未起来。Worker 侧 OTLP 发出得不到接收，表现为“静默不发”；直连 Langfuse 正常是因为绕过了 collector。endpoint、headers、`retry_on_failure`、`batch` 与 bridge 网络/DNS 均已实测无误（见下），不是出口配置本身的问题。

## 修复

- `examples/observability/collector.yaml`、`collector.agentloop.yaml`：去掉 `file_storage` 扩展与持久队列，`sending_queue` 改为内存队列（`enabled: true`、`queue_size: 1000`），保留 `retry_on_failure`。内存队列不依赖目录属主，启动不再依赖卷权限。
- `examples/observability/compose.yaml`：移除已不再使用的 `collector` 卷挂载与卷声明。

## 复验（本沙箱实测，2026-12-28）

隔离 bridge 网络 `t57ce-net2`，接收端为同网络、别名 `langfuse` 的 Python OTLP 捕获服务（监听 3000，非 Langfuse 本体）：

- 修复前（精确 `collector.yaml` + 全新命名卷）：collector 启动即退出，`permission denied`（复现）。
- 修复后 `collector.yaml`（无卷）：启动正常；向 `127.0.0.1:14318/v1/traces` 发 JSON span 返回 200，捕获端收到 `POST /api/public/otel/v1/traces len=293 ct=application/x-protobuf auth=True ingestion=4`。
- 修复后 `collector.agentloop.yaml`：同样启动正常并转发（`len=203 ct=application/x-protobuf`，使用 `x-arms-*` 头）。

## 边界

捕获端仅验证 collector→OTLP 端点的路径拼接、protobuf 编码与请求头转发，未在本轮重新拉起完整 Langfuse v4 栈做入库读回（共享 `langfuse-deploy-*` 实例未写）。Langfuse OTLP 入库本身已由上轮 `t57-real-turn-20261227` 直发证据证明；本轮证明的是 collector 出口不再静默丢包。

## 代码与测试

- `go build ./...`（controller + service）：PASS；`go vet ./internal/server/... ./internal/observability/... ./internal/resourcereader/...`：PASS。
- 定向测试 `go test ./internal/server/ -run 'TestTraceReadbackWithoutCRClient|TestTraceWorkersWithoutCRClient|TestLangfuse|TestTracing|TestObservability|TestTrace' -count=1`：PASS（11.126s）。
- YAML 语法校验（PyYAML）：三文件均 OK。
