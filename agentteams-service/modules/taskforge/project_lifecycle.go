package taskforge

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// ErrCompletionGate means a project still has non-terminal tasks.
var ErrCompletionGate = errors.New("taskforge: project completion gate failed")

// TransitionProject applies an explicit project lifecycle action:
// pause active->paused, resume paused->active, complete active->completed
// (all tasks terminal), cancel active|paused->cancelled.
func (s *Store) TransitionProject(ctx context.Context, uid, action, actorType, actorID, requestID string) (*Project, error) {
	action = strings.TrimSpace(action)
	var target string
	switch action {
	case "pause":
		target = "paused"
	case "resume":
		target = "active"
	case "complete":
		target = "completed"
	case "cancel":
		target = "cancelled"
	default:
		return nil, fmt.Errorf("%w: unknown project action %q", ErrInvalidTransition, action)
	}
	now := s.now()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("taskforge: begin: %w", err)
	}
	defer tx.Rollback()

	var status string
	var version int64
	err = tx.QueryRowContext(ctx, "SELECT status, version FROM projects WHERE project_uid = ? FOR UPDATE", uid).Scan(&status, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("taskforge: lock project: %w", err)
	}
	allowed := false
	switch action {
	case "pause":
		allowed = status == "active"
	case "resume":
		allowed = status == "paused"
	case "complete":
		allowed = status == "active"
	case "cancel":
		allowed = status == "active" || status == "paused"
	}
	if !allowed {
		return nil, fmt.Errorf("%w: project %s cannot %s", ErrInvalidTransition, status, action)
	}
	if action == "complete" {
		var open int
		if err := tx.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM tasks WHERE project_uid = ? AND status NOT IN ('completed','cancelled')", uid).Scan(&open); err != nil {
			return nil, fmt.Errorf("taskforge: completion gate: %w", err)
		}
		if open > 0 {
			return nil, fmt.Errorf("%w: %d non-terminal task(s)", ErrCompletionGate, open)
		}
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE projects SET status = ?, version = version + 1, updated_at = ? WHERE project_uid = ?",
		target, now, uid); err != nil {
		return nil, fmt.Errorf("taskforge: update project: %w", err)
	}
	if err := appendAudit(ctx, tx, requestID, "project."+action, "", uid, "",
		actorType, actorID, version+1, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("taskforge: commit: %w", err)
	}
	return s.GetProject(ctx, uid)
}
