CREATE TABLE IF NOT EXISTS task_events (
  id BIGINT AUTO_INCREMENT NOT NULL PRIMARY KEY,
  event_id VARCHAR(64) NOT NULL UNIQUE,
  seq BIGINT NOT NULL,                              -- per-task 单调序号
  task_id VARCHAR(64) NOT NULL,
  team_uid CHAR(26) NULL,
  project_uid CHAR(26) NULL,
  kind VARCHAR(64) NOT NULL,
  from_status VARCHAR(32) NULL,
  to_status VARCHAR(32) NULL,
  actor_type VARCHAR(16) NULL,
  actor_id VARCHAR(128) NULL,
  on_behalf_of_type VARCHAR(16) NULL,
  on_behalf_of_id VARCHAR(128) NULL,
  action VARCHAR(64) NULL,
  payload_json JSON NULL,
  checkpoint_id VARCHAR(64) NULL,
  idempotency_key VARCHAR(191) NULL,
  source VARCHAR(32) NOT NULL DEFAULT 'live',       -- live|imported|restore|system
  created_at DATETIME(6) NOT NULL,
  UNIQUE KEY uk_task_events_seq (task_id, seq),
  KEY idx_task_events_task_created (task_id, created_at),
  KEY idx_task_events_project (project_uid, created_at),
  KEY idx_task_events_kind (kind, created_at),
  KEY idx_task_events_checkpoint (checkpoint_id)
);
