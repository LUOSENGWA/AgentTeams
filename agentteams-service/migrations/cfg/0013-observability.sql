-- cfg.observability_settings: singleton observability (tracing) configuration
-- document, mirroring the agentteams-observability Secret the controller
-- reads/writes when KINE is on. One row, id='observability', holding the
-- same config.json document; the controller's service-backed path reads and
-- writes here instead of the CR API.
CREATE TABLE IF NOT EXISTS observability_settings (
  id          VARCHAR(32) NOT NULL PRIMARY KEY,
  config_json JSON NOT NULL,
  version     BIGINT NOT NULL DEFAULT 1,
  updated_at  DATETIME(6) NOT NULL
)
