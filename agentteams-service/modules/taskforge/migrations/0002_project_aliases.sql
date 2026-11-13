CREATE TABLE IF NOT EXISTS project_aliases (
  project_uid CHAR(26) NOT NULL,
  source VARCHAR(32) NOT NULL,                 -- legacy|controller|import
  legacy_team VARCHAR(64) NOT NULL DEFAULT '',
  legacy_key VARCHAR(64) NOT NULL,
  PRIMARY KEY (source, legacy_team, legacy_key),
  KEY idx_project_alias_uid (project_uid)
);
