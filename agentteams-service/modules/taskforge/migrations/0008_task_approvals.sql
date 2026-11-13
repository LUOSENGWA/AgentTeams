CREATE TABLE IF NOT EXISTS task_approvals (
  approval_id CHAR(26) NOT NULL PRIMARY KEY,
  team_uid CHAR(26) NULL,
  project_uid CHAR(26) NULL,
  task_id VARCHAR(64) NOT NULL,
  checkpoint_id VARCHAR(64) NULL,
  action VARCHAR(32) NOT NULL,                     -- restore|delete|...
  requested_by_uid CHAR(26) NOT NULL,
  approver_uid CHAR(26) NULL,
  status ENUM('pending','approved','rejected','expired') NOT NULL DEFAULT 'pending',
  request_id VARCHAR(64) NULL,
  reason VARCHAR(2048) NULL,
  comment VARCHAR(2048) NULL,
  version BIGINT NOT NULL DEFAULT 1,
  expires_at DATETIME(6) NULL,
  created_at DATETIME(6) NOT NULL,
  decided_at DATETIME(6) NULL,
  UNIQUE KEY uk_task_approvals_request (task_id, action, request_id),
  KEY idx_task_approvals_task_status (task_id, status, created_at),
  KEY idx_task_approvals_project_status (project_uid, status, created_at),
  KEY idx_task_approvals_approver (approver_uid, status, created_at)
);
