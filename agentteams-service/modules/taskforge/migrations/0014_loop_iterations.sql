CREATE TABLE IF NOT EXISTS loop_iterations (
  id VARCHAR(64) NOT NULL PRIMARY KEY,
  loop_id VARCHAR(64) NOT NULL,
  occurrence_id VARCHAR(64) NOT NULL,
  n INT NOT NULL,
  status VARCHAR(32) NOT NULL DEFAULT 'pending',
  dispatch_ref VARCHAR(191) NULL,
  executor_type VARCHAR(16) NULL,
  executor_id VARCHAR(128) NULL,
  critic_type VARCHAR(16) NULL,
  critic_id VARCHAR(128) NULL,
  review_verdict VARCHAR(32) NULL,                  -- achieved|not_achieved|undecidable
  next_action VARCHAR(32) NULL,                     -- continue|adjust|wait|end
  summary VARCHAR(2048) NULL,
  metrics_json JSON NULL,
  submission_id VARCHAR(128) NULL,
  started_at DATETIME(6) NULL,
  finished_at DATETIME(6) NULL,
  created_at DATETIME(6) NOT NULL,
  updated_at DATETIME(6) NOT NULL,
  UNIQUE KEY uk_loop_iteration_n (loop_id, n),
  KEY idx_iteration_occurrence (occurrence_id, n),
  KEY idx_iteration_status (status, updated_at)
);
