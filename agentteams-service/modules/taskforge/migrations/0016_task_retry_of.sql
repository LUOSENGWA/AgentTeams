ALTER TABLE tasks
  ADD COLUMN retry_of_task_id VARCHAR(64) NULL,
  ADD KEY idx_tasks_retry_of (retry_of_task_id);
