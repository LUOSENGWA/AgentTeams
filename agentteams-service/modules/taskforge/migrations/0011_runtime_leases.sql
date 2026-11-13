CREATE TABLE IF NOT EXISTS runtime_leases (
  scope VARCHAR(128) NOT NULL PRIMARY KEY,          -- taskforge:write
  holder_id VARCHAR(128) NOT NULL,
  lease_until DATETIME(6) NOT NULL,
  version BIGINT NOT NULL DEFAULT 1,
  updated_at DATETIME(6) NOT NULL
);
