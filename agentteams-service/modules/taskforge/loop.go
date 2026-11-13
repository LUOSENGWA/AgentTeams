package taskforge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Loop is the work.loops read model.
type Loop struct {
	ID               string          `json:"id"`
	TeamUID          string          `json:"team_uid"`
	ProjectUID       string          `json:"project_uid"`
	Name             string          `json:"name"`
	Goal             string          `json:"goal,omitempty"`
	Trigger          json.RawMessage `json:"trigger"`
	Status           string          `json:"status"`
	MaxIterations    *int            `json:"max_iterations,omitempty"`
	CurrentIteration int             `json:"current_iteration"`
	MinInterval      int             `json:"min_interval_seconds"`
	MaxInterval      int             `json:"max_interval_seconds"`
	Version          int64           `json:"version"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
}

type CreateLoopInput struct {
	ID            string
	TeamUID       string
	ProjectUID    string
	Name          string
	Goal          string
	Trigger       json.RawMessage
	MaxIterations int
	MinInterval   int
	MaxInterval   int
	ActorType     string
	ActorID       string
	RequestID     string
}

type LoopOccurrence struct {
	ID          string    `json:"id"`
	LoopID      string    `json:"loop_id"`
	TriggerKind string    `json:"trigger_kind"`
	WindowStart time.Time `json:"window_start"`
	Status      string    `json:"status"`
	Attempt     int       `json:"attempt"`
	CreatedAt   time.Time `json:"created_at"`
}

// CreateLoop validates the guardrail-required fields and inserts an active
// loop. max_iterations is required (no implicit cap), intervals default to
// 60/3600 seconds.
func (s *Store) CreateLoop(ctx context.Context, in CreateLoopInput) (*Loop, error) {
	if strings.TrimSpace(in.TeamUID) == "" || strings.TrimSpace(in.ProjectUID) == "" || strings.TrimSpace(in.Name) == "" {
		return nil, fmt.Errorf("%w: team_uid, project_uid and name are required", ErrInvalidRequest)
	}
	if in.MaxIterations <= 0 {
		return nil, fmt.Errorf("%w: max_iterations is required", ErrInvalidRequest)
	}
	if len(in.Trigger) == 0 || !json.Valid(in.Trigger) {
		return nil, fmt.Errorf("%w: trigger must be valid JSON", ErrInvalidRequest)
	}
	if in.MinInterval <= 0 {
		in.MinInterval = 60
	}
	if in.MaxInterval <= 0 {
		in.MaxInterval = 3600
	}
	if in.MinInterval > in.MaxInterval {
		return nil, fmt.Errorf("%w: min_interval_seconds > max_interval_seconds", ErrInvalidRequest)
	}
	var projectStatus string
	err := s.DB.QueryRowContext(ctx, "SELECT status FROM projects WHERE project_uid = ?", in.ProjectUID).Scan(&projectStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("taskforge: loop project: %w", err)
	}
	if projectStatus != "active" {
		return nil, ErrProjectInactive
	}
	id := in.ID
	if id == "" {
		generated, err := newID("loop-")
		if err != nil {
			return nil, err
		}
		id = generated
	}
	now := s.now()
	if _, err := s.DB.ExecContext(ctx, `
INSERT INTO loops (id, team_uid, project_uid, name, goal, trigger_json, status, max_iterations,
                   current_iteration, min_interval_seconds, max_interval_seconds, version,
                   created_by_type, created_by_id, created_at, updated_at)
VALUES (?, ?, ?, ?, NULLIF(?, ''), ?, 'active', ?, 0, ?, ?, 1, NULLIF(?, ''), NULLIF(?, ''), ?, ?)`,
		id, in.TeamUID, in.ProjectUID, in.Name, in.Goal, in.Trigger, in.MaxIterations,
		in.MinInterval, in.MaxInterval, in.ActorType, in.ActorID, now, now); err != nil {
		if isDuplicate(err) {
			return nil, ErrConflict
		}
		return nil, fmt.Errorf("taskforge: insert loop: %w", err)
	}
	return s.GetLoop(ctx, id)
}

func (s *Store) GetLoop(ctx context.Context, id string) (*Loop, error) {
	loop := &Loop{}
	var maxIterations sql.NullInt64
	err := s.DB.QueryRowContext(ctx, `
SELECT id, team_uid, project_uid, name, COALESCE(goal,''), trigger_json, status, max_iterations,
       current_iteration, min_interval_seconds, max_interval_seconds, version, created_at, updated_at
FROM loops WHERE id = ?`, id).
		Scan(&loop.ID, &loop.TeamUID, &loop.ProjectUID, &loop.Name, &loop.Goal, &loop.Trigger,
			&loop.Status, &maxIterations, &loop.CurrentIteration, &loop.MinInterval,
			&loop.MaxInterval, &loop.Version, &loop.CreatedAt, &loop.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("taskforge: get loop: %w", err)
	}
	if maxIterations.Valid {
		value := int(maxIterations.Int64)
		loop.MaxIterations = &value
	}
	return loop, nil
}

func (s *Store) ListLoops(ctx context.Context, projectUID, status string, limit int) ([]*Loop, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	query := `
SELECT id, team_uid, project_uid, name, COALESCE(goal,''), trigger_json, status, max_iterations,
       current_iteration, min_interval_seconds, max_interval_seconds, version, created_at, updated_at
FROM loops WHERE 1=1`
	args := []any{}
	if projectUID != "" {
		query += " AND project_uid = ?"
		args = append(args, projectUID)
	}
	if status != "" {
		query += " AND status = ?"
		args = append(args, status)
	}
	query += " ORDER BY updated_at DESC, id ASC LIMIT ?"
	args = append(args, limit)
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("taskforge: list loops: %w", err)
	}
	defer rows.Close()
	var out []*Loop
	for rows.Next() {
		loop := &Loop{}
		var maxIterations sql.NullInt64
		if err := rows.Scan(&loop.ID, &loop.TeamUID, &loop.ProjectUID, &loop.Name, &loop.Goal,
			&loop.Trigger, &loop.Status, &maxIterations, &loop.CurrentIteration,
			&loop.MinInterval, &loop.MaxInterval, &loop.Version, &loop.CreatedAt, &loop.UpdatedAt); err != nil {
			return nil, fmt.Errorf("taskforge: scan loop: %w", err)
		}
		if maxIterations.Valid {
			value := int(maxIterations.Int64)
			loop.MaxIterations = &value
		}
		out = append(out, loop)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("taskforge: list loops: %w", err)
	}
	return out, nil
}

// SetLoopStatus applies pause/resume.
func (s *Store) SetLoopStatus(ctx context.Context, id, action, actorType, actorID, requestID string) (*Loop, error) {
	var target string
	var allowed string
	switch action {
	case "pause":
		target, allowed = "paused", "active"
	case "resume":
		target, allowed = "active", "paused"
	default:
		return nil, fmt.Errorf("%w: unknown loop action %q", ErrInvalidTransition, action)
	}
	now := s.now()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("taskforge: begin: %w", err)
	}
	defer tx.Rollback()
	var status string
	err = tx.QueryRowContext(ctx, "SELECT status FROM loops WHERE id = ? FOR UPDATE", id).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("taskforge: lock loop: %w", err)
	}
	if status != allowed {
		return nil, fmt.Errorf("%w: loop %s cannot %s", ErrInvalidTransition, status, action)
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE loops SET status = ?, version = version + 1, updated_at = ? WHERE id = ?", target, now, id); err != nil {
		return nil, fmt.Errorf("taskforge: update loop: %w", err)
	}
	if err := appendAudit(ctx, tx, requestID, "loop."+action, "", "", "", actorType, actorID, 1, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("taskforge: commit: %w", err)
	}
	return s.GetLoop(ctx, id)
}

// TriggerLoop creates one manual occurrence; the unique window key makes a
// duplicate trigger in the same instant a conflict.
func (s *Store) TriggerLoop(ctx context.Context, id string) (*LoopOccurrence, error) {
	now := s.now()
	loop, err := s.GetLoop(ctx, id)
	if err != nil {
		return nil, err
	}
	if loop.Status != "active" {
		return nil, fmt.Errorf("%w: loop is %s", ErrInvalidTransition, loop.Status)
	}
	occurrenceID, err := newID("occ-")
	if err != nil {
		return nil, err
	}
	occurrence := &LoopOccurrence{ID: occurrenceID, LoopID: id, TriggerKind: "manual", WindowStart: now, Status: "pending", CreatedAt: now}
	if _, err := s.DB.ExecContext(ctx, `
INSERT INTO loop_occurrences (id, loop_id, trigger_kind, window_start, status, attempt, created_at, updated_at)
VALUES (?, ?, 'manual', ?, 'pending', 0, ?, ?)`, occurrence.ID, id, now, now, now); err != nil {
		if isDuplicate(err) {
			return nil, ErrConflict
		}
		return nil, fmt.Errorf("taskforge: trigger loop: %w", err)
	}
	return occurrence, nil
}

func (s *Store) ListLoopOccurrences(ctx context.Context, loopID string, limit int) ([]*LoopOccurrence, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	rows, err := s.DB.QueryContext(ctx, `
SELECT id, loop_id, trigger_kind, window_start, status, attempt, created_at
FROM loop_occurrences WHERE loop_id = ? ORDER BY window_start DESC, id ASC LIMIT ?`, loopID, limit)
	if err != nil {
		return nil, fmt.Errorf("taskforge: list occurrences: %w", err)
	}
	defer rows.Close()
	var out []*LoopOccurrence
	for rows.Next() {
		occurrence := &LoopOccurrence{}
		if err := rows.Scan(&occurrence.ID, &occurrence.LoopID, &occurrence.TriggerKind,
			&occurrence.WindowStart, &occurrence.Status, &occurrence.Attempt, &occurrence.CreatedAt); err != nil {
			return nil, fmt.Errorf("taskforge: scan occurrence: %w", err)
		}
		out = append(out, occurrence)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("taskforge: list occurrences: %w", err)
	}
	return out, nil
}
