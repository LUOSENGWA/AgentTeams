CREATE TABLE IF NOT EXISTS task_checkpoints (
  checkpoint_id VARCHAR(64) NOT NULL PRIMARY KEY,
  team_uid CHAR(26) NULL,
  project_uid CHAR(26) NULL,
  task_id VARCHAR(64) NOT NULL,
  seq BIGINT NOT NULL,
  kind VARCHAR(32) NOT NULL,                        -- auto|manual|pre_restore|imported
  name VARCHAR(255) NULL,
  state_json JSON NOT NULL,
  state_hash CHAR(64) NOT NULL,
  parent_checkpoint_id VARCHAR(64) NULL,
  restore_of_checkpoint_id VARCHAR(64) NULL,
  created_by_type VARCHAR(16) NULL,
  created_by_id VARCHAR(128) NULL,
  pinned TINYINT(1) NOT NULL DEFAULT 0,
  expires_at DATETIME(6) NULL,
  created_at DATETIME(6) NOT NULL,
  UNIQUE KEY uk_task_checkpoints (task_id, seq, kind, state_hash),
  KEY idx_task_checkpoints_task_created (task_id, created_at),
  KEY idx_task_checkpoints_restore (restore_of_checkpoint_id),
  KEY idx_task_checkpoints_gc (pinned, expires_at)
);
