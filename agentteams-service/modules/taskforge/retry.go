package taskforge

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// CreateRetryTask implements the confirmed lifecycle rule: revision/blocked
// remain terminal; a retry creates a new planned task linked by
// retry_of_task_id. The original task and its audit trail are untouched.
func (s *Store) CreateRetryTask(ctx context.Context, originalID, actorType, actorID, requestID string) (*Task, error) {
	if originalID == "" {
		return nil, fmt.Errorf("%w: original task id is required", ErrInvalidRequest)
	}
	if actorType != "human" && actorType != "leader" && actorType != "worker" {
		return nil, ErrActorNotAllowed
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("taskforge: begin: %w", err)
	}
	defer tx.Rollback()

	var projectUID, teamID, title, description, status string
	var priority int
	var attempt int64
	err = tx.QueryRowContext(ctx, `
SELECT project_uid, COALESCE(executing_team_id,''), title, COALESCE(description,''), priority, status, attempt
FROM tasks WHERE id = ? FOR UPDATE`, originalID).
		Scan(&projectUID, &teamID, &title, &description, &priority, &status, &attempt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("taskforge: lock original task: %w", err)
	}
	if status != "revision" && status != "blocked" {
		return nil, fmt.Errorf("%w: only revision/blocked tasks can be retried", ErrInvalidTransition)
	}
	taskID, err := newID("task-")
	if err != nil {
		return nil, err
	}
	now := s.now()
	if _, err := tx.ExecContext(ctx, `
INSERT INTO tasks (id, project_uid, executing_team_id, title, description, status, priority,
  creator_type, creator_id, attempt, version, retry_of_task_id, created_at, updated_at)
VALUES (?, ?, NULLIF(?, ''), ?, NULLIF(?, ''), 'planned', ?, ?, ?, ?, 1, ?, ?, ?)`,
		taskID, projectUID, teamID, title, description, priority, actorType, actorID, attempt+1, originalID, now, now); err != nil {
		return nil, fmt.Errorf("taskforge: insert retry task: %w", err)
	}
	if err := appendEvent(ctx, tx, taskID, projectUID, teamID, 1, "retried", status, "planned", actorType, actorID,
		map[string]any{"retry_of_task_id": originalID, "attempt": attempt + 1}, now); err != nil {
		return nil, err
	}
	if err := appendOutbox(ctx, tx, taskID, projectUID, teamID, "retried", "planned", actorType, actorID, now); err != nil {
		return nil, err
	}
	if err := appendAudit(ctx, tx, requestID, "task.retry", taskID, projectUID, teamID, actorType, actorID, 1, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("taskforge: commit retry task: %w", err)
	}
	return s.GetTask(ctx, taskID)
}
