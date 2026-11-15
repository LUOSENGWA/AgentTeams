# Resources module operations

Generated from agentteams-service/internal/kernel/operations/resources-operations.json — do not edit.

Regenerate with: go run ./cmd/gen-operations -module resources

| Operation | Method | Path | Authz | Audit | Description |
|---|---|---|---|---|---|
| `worker.create` | POST | `/api/v1/workers` | create/worker | yes | Create a worker (service R1 slice; container is started by the controller) |
| `worker.get` | GET | `/api/v1/workers/{name}` | get/worker | no | Get one worker by name |
| `worker.list` | GET | `/api/v1/workers` | list/worker | no | List workers |

## Parameters

### worker.create

- `name` (body) (required) — Worker name
- `team` (body) — Owning team
- `runtime` (body) — Worker runtime (qwenpaw/openclaw/hermes)
- `image` (body) — Worker image override

### worker.get

- `name` (path) (required) — Worker name

### worker.list

- `team` (query) — Filter by team
- `limit` (query) — Page size
- `cursor` (query) — Page cursor

