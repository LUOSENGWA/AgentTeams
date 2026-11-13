CREATE TABLE IF NOT EXISTS task_artifacts (
  artifact_id VARCHAR(64) NOT NULL PRIMARY KEY,
  task_id VARCHAR(64) NOT NULL,
  team_uid CHAR(26) NULL,
  project_uid CHAR(26) NULL,
  name VARCHAR(512) NOT NULL,
  object_key VARCHAR(1024) NOT NULL,
  sha256 CHAR(64) NOT NULL,
  size BIGINT NOT NULL DEFAULT 0,
  version BIGINT NOT NULL DEFAULT 1,
  content_type VARCHAR(128) NULL,
  source VARCHAR(32) NOT NULL DEFAULT 'worker',
  registered_by_type VARCHAR(16) NULL,
  registered_by_id VARCHAR(128) NULL,
  created_at DATETIME(6) NOT NULL,
  UNIQUE KEY uk_task_artifacts_object (object_key(255), version),
  KEY idx_task_artifacts_task (task_id, created_at),
  KEY idx_task_artifacts_project (project_uid, created_at)
);
