CREATE TABLE IF NOT EXISTS projects (
  project_uid   CHAR(26) NOT NULL PRIMARY KEY,          -- ULID，全局唯一
  project_key   VARCHAR(64) NOT NULL,                    -- legacy project_id / 人类可读
  owner_scope   ENUM('team','cross_team','global') NOT NULL,
  owner_team_id CHAR(26) NULL,                           -- team/cross_team 的牵头团队；global=NULL
  owner_team_key CHAR(26) GENERATED ALWAYS AS (IFNULL(owner_team_id,'')) STORED,
  name          VARCHAR(512) NOT NULL,
  status        VARCHAR(32) NOT NULL DEFAULT 'active',  -- active|paused|completed|cancelled
  owner_type    VARCHAR(16) NULL,                        -- human|agent|room|channel|unknown
  owner_id      VARCHAR(128) NULL,
  created_by_type VARCHAR(16) NULL,
  created_by_id VARCHAR(128) NULL,
  origin_room_id VARCHAR(128) NULL,                      -- provenance；不是 project_rooms
  source_session_id VARCHAR(128) NULL,
  pause_sources_json JSON NULL,
  version       BIGINT NOT NULL DEFAULT 1,
  metadata_json JSON NULL,
  created_at    DATETIME(6) NOT NULL,
  updated_at    DATETIME(6) NOT NULL,
  UNIQUE KEY uk_projects_owner_key (owner_scope, owner_team_key, project_key),
  KEY idx_projects_owner_status (owner_scope, owner_team_id, status, updated_at),
  KEY idx_projects_owner (owner_type, owner_id, updated_at),
  KEY idx_projects_key (project_key)
);
