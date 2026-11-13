CREATE TABLE IF NOT EXISTS tasks (
  id            VARCHAR(64) NOT NULL PRIMARY KEY,        -- task_id（legacy task_id）
  project_uid   CHAR(26) NOT NULL,
  executing_team_id CHAR(26) NULL,                       -- 执行团队；global 任务可 NULL
  title         VARCHAR(512) NOT NULL,
  description   TEXT NULL,
  status        VARCHAR(32) NOT NULL DEFAULT 'planned',  -- 9 态，见 task-transitions.json
  priority      TINYINT NOT NULL DEFAULT 3,              -- 1 最高，5 最低
  assignee_type VARCHAR(16) NULL,
  assignee_id   VARCHAR(128) NULL,
  creator_type  VARCHAR(16) NULL,
  creator_id    VARCHAR(128) NULL,
  origin_conversation_id VARCHAR(128) NULL,
  origin_message_id VARCHAR(128) NULL,
  origin_room_id VARCHAR(128) NULL,
  request_ref   VARCHAR(191) NULL,
  result_ref    VARCHAR(1024) NULL,
  acceptance_ref VARCHAR(1024) NULL,
  decision_status VARCHAR(32) NULL,                      -- 审批决策，不是 result_status
  blocked_reason VARCHAR(1024) NULL,
  flags_json    JSON NULL,                               -- result_status/type/language/... + legacy_*
  needs_reconcile TINYINT(1) NOT NULL DEFAULT 0,
  submission_id VARCHAR(128) NULL,
  lease_id      VARCHAR(64) NULL,
  lease_holder_type VARCHAR(16) NULL,
  lease_holder_id VARCHAR(128) NULL,
  lease_until   DATETIME(6) NULL,
  attempt       BIGINT NOT NULL DEFAULT 0,
  version       BIGINT NOT NULL DEFAULT 1,
  metadata_json JSON NULL,
  created_at    DATETIME(6) NOT NULL,
  updated_at    DATETIME(6) NOT NULL,
  KEY idx_tasks_project_status (project_uid, status, updated_at),
  KEY idx_tasks_team_status (executing_team_id, status, updated_at),
  KEY idx_tasks_assignee (assignee_id, status, updated_at),
  KEY idx_tasks_lease (lease_until),
  KEY idx_tasks_reconcile (needs_reconcile, updated_at),
  KEY idx_tasks_request_ref (request_ref)
);
