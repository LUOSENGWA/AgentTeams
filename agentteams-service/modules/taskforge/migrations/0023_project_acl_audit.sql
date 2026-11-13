CREATE TABLE IF NOT EXISTS project_acl_audit (
  audit_id CHAR(26) NOT NULL PRIMARY KEY,
  project_uid CHAR(26) NOT NULL,
  actor_type VARCHAR(16) NOT NULL,
  actor_id VARCHAR(128) NOT NULL,
  action VARCHAR(64) NOT NULL,
  subject_type VARCHAR(16) NULL,
  subject_id VARCHAR(128) NULL,
  detail_json JSON NULL,
  acl_version BIGINT NOT NULL,
  created_at DATETIME(6) NOT NULL,
  KEY idx_project_acl_audit_project (project_uid, created_at),
  KEY idx_project_acl_audit_action (action, created_at)
);
