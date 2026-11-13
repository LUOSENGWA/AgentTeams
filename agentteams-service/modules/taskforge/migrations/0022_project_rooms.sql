CREATE TABLE IF NOT EXISTS project_rooms (
  room_id VARCHAR(128) NOT NULL PRIMARY KEY,
  project_uid CHAR(26) NOT NULL,
  is_primary TINYINT NOT NULL DEFAULT 0,
  created_at DATETIME(6) NOT NULL,
  KEY idx_project_rooms_project (project_uid, is_primary)
);
