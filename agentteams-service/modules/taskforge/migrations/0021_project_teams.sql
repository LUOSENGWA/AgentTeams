CREATE TABLE IF NOT EXISTS project_teams (
  project_uid CHAR(26) NOT NULL,
  team_uid CHAR(26) NOT NULL,
  workspace_scope VARCHAR(1024) NOT NULL DEFAULT '',
  access_mode ENUM('rw','ro') NOT NULL DEFAULT 'ro',
  version BIGINT NOT NULL DEFAULT 1,
  created_at DATETIME(6) NOT NULL,
  updated_at DATETIME(6) NOT NULL,
  PRIMARY KEY (project_uid, team_uid),
  KEY idx_project_teams_team (team_uid, project_uid)
);
