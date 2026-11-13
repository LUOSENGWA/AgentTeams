CREATE TABLE IF NOT EXISTS outbox (
  id BIGINT AUTO_INCREMENT NOT NULL PRIMARY KEY,
  event_id VARCHAR(64) NOT NULL UNIQUE,
  scope VARCHAR(32) NOT NULL DEFAULT 'task',
  team_uid CHAR(26) NULL,
  project_uid CHAR(26) NULL,
  task_id VARCHAR(64) NULL,
  event_type VARCHAR(64) NOT NULL,
  destination VARCHAR(64) NOT NULL DEFAULT 'matrix_room',
  destination_ref VARCHAR(255) NULL,
  payload_json JSON NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'pending',   -- pending|published|superseded|failed|dead
  attempts INT NOT NULL DEFAULT 0,
  next_attempt_at DATETIME(6) NULL,
  last_error VARCHAR(1024) NULL,
  published_at DATETIME(6) NULL,
  created_at DATETIME(6) NOT NULL,
  updated_at DATETIME(6) NOT NULL,
  KEY idx_outbox_pending (status, next_attempt_at),
  KEY idx_outbox_task (task_id, created_at),
  KEY idx_outbox_project (project_uid, created_at)
);
