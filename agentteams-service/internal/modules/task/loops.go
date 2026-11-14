package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Loop is a recurring iteration spec (work.loops).
type Loop struct {
	ID               string
	TeamUID          string
	ProjectUID       string
	Name             string
	Goal             string
	Trigger          json.RawMessage
	Status           string
	PauseSources     []string
	MaxIterations    int
	CurrentIteration int
	MaxHumanTouch    int
	HumanTouchUsed   int
	MinIntervalSec   int
	MaxIntervalSec   int
	Version          int64
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// ErrLoopNotFound marks a missing loop.
var ErrLoopNotFound = errors.New("task: loop not found")

const loopColumns = "id, team_uid, project_uid, name, goal, trigger_json, status, pause_sources_json, max_iterations, current_iteration, max_human_touch, human_touch_used, min_interval_seconds, max_interval_seconds, version, created_at, updated_at"

// ListLoops lists loops by project/team/status.
func (s *Store) ListLoops(ctx context.Context, projectUID, teamUID, status string, limit int) ([]*Loop, error) {
	q := "SELECT " + loopColumns + " FROM loops WHERE 1=1"
	args := []any{}
	if projectUID != "" {
		q += " AND project_uid = ?"
		args = append(args, projectUID)
	}
	if teamUID != "" {
		q += " AND team_uid = ?"
		args = append(args, teamUID)
	}
	if status != "" {
		q += " AND status = ?"
		args = append(args, status)
	}
	q += " ORDER BY updated_at DESC"
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	q += " LIMIT ?"
	args = append(args, limit)
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("task: list loops: %w", err)
	}
	defer rows.Close()
	var out []*Loop
	for rows.Next() {
		l, err := scanLoop(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// GetLoop reads a loop by id or by name.
func (s *Store) GetLoop(ctx context.Context, idOrName string) (*Loop, error) {
	row := s.DB.QueryRowContext(ctx, "SELECT "+loopColumns+" FROM loops WHERE id = ? OR name = ? LIMIT 1", idOrName, idOrName)
	l, err := scanLoop(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrLoopNotFound
	}
	return l, err
}

func scanLoop(r rowScanner) (*Loop, error) {
	var l Loop
	var goal sql.NullString
	var trigger, pause []byte
	var maxIter, maxHuman, minI, maxI sql.NullInt64
	err := r.Scan(&l.ID, &l.TeamUID, &l.ProjectUID, &l.Name, &goal, &trigger, &l.Status, &pause, &maxIter, &l.CurrentIteration, &maxHuman, &l.HumanTouchUsed, &minI, &maxI, &l.Version, &l.CreatedAt, &l.UpdatedAt)
	if err != nil {
		return nil, err
	}
	l.Goal = goal.String
	l.Trigger = trigger
	if len(pause) > 0 {
		_ = json.Unmarshal(pause, &l.PauseSources)
	}
	l.MaxIterations = int(maxIter.Int64)
	l.MaxHumanTouch = int(maxHuman.Int64)
	l.MinIntervalSec = int(minI.Int64)
	l.MaxIntervalSec = int(maxI.Int64)
	return &l, nil
}
