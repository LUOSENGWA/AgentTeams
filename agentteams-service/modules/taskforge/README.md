# TaskForge work schema (R3-1)

This directory owns the **work** database schema. It is intentionally separate
from the service kernel: the kernel migrates res/ops, while TaskForge owns
work (45/55).

## Database backend vs SQL dialect

- **SQL dialect**: MySQL (MySQL 8.0+ / OceanBase MySQL / seekdb 5.7 compatible subset), D6/D88.
- **Product backend**: OceanBase is the default; seekdb is the optional
  single-node/embedded backend. A local MySQL 8 server is only a **dialect
  surrogate**, not the product backend (43).
- TaskForge does **not** own or start a database. Its DSN points at the
  unified OceanBase/seekdb instance and its work schema.
- SQLite and PostgreSQL are not v1 TaskForge business backends.

## R3-0 decisions taken here

1. **Work-only split.** The T1 baseline's last block (teams, project_teams,
   project_members, project_rooms, team_rooms) is res, already built by
   R2 0002–0008 (ACL version). It is excluded; only the 20 work objects are
   migrated.
2. **One statement per file.** The existing runner rule (58 O4) is kept:
   0001_projects.sql … 0023_project_acl_audit.sql each contain exactly one
   CREATE TABLE. `schema_migrations` is created by the runner, not a
   migration.
3. **Process shape (interim).** `cmd/taskforge-migrate` is a standalone
   binary using the same module package. The TaskForge runtime process and
   module supervisor are R3-2 work; embedding the schema runner in the service
   would violate the work/res ownership split.
4. **Outbox ownership.** `work.outbox` belongs to TaskForge: only the
   taskforge process writes/cleans it. The service kernel's ops.outbox is a
   different stream; nothing is dual-written. `work.audit_events` and
   `work.runtime_leases` likewise belong to TaskForge.
5. **DSN and ledger.** `AGENTTEAMS_TASKFORGE_WORK_DSN` (or `-work-dsn`).
   The ledger is `schema_migrations(version, name, checksum_sha256,
   applied_at)`. A changed file is a hard error. There is no distributed
   migration lease yet; run the binary once per environment. DDL is
   `IF NOT EXISTS`, so a crash between DDL and ledger insert is repaired by
   re-running.

## Tables (20)

projects, project_aliases, tasks, task_dependencies, task_events,
task_checkpoints, task_artifacts, task_approvals, outbox, audit_events,
runtime_leases, loops, loop_occurrences, loop_iterations, task_policies, approval_requests, project_members, project_teams, project_rooms, project_acl_audit.

## Test

```bash
# Product backend: seekdb (the test creates/drops its own database)
AGENTTEAMS_TEST_RES_DSN='root:@tcp(127.0.0.1:13307)/res?parseTime=true' \
  go test -tags integration ./modules/taskforge/

# Dialect surrogate only: local MySQL 8 is allowed for conformance, not production.
AGENTTEAMS_TEST_RES_DSN='root:...@tcp(127.0.0.1:13306)/res?parseTime=true' \
  go test -tags integration ./modules/taskforge/
```

The test asserts 21 tables (20 + ledger), the generated
`projects.owner_team_key` column, idempotent re-apply, and checksum drift
rejection on seekdb and on the MySQL 8 dialect surrogate.

## Outbox dispatcher

`cmd/taskforge-dispatcher -work-dsn ... -endpoint https://bridge/events`
polls `work.outbox` with SKIP LOCKED and POSTs each event as JSON; 2xx marks
published, errors retry with exponential backoff and become dead after
MaxAttempts. The dispatcher is transport-agnostic (Publisher interface); the
HTTP publisher is the first adapter.

## HTTP API (R3-3 draft)

`cmd/taskforge-api -work-dsn ... -listen 127.0.0.1:8099 -internal-token ...`
serves task create/get/list, explicit transitions (`:claim`, `:submit`, ...),
and the timeline. It is an internal backend: role/team authorization belongs
to the Controller in front of it.
