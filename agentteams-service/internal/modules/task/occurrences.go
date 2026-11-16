package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Occurrence is one trigger window of a loop (work.loop_occurrences).
type Occurrence struct {
	ID          string
	LoopID      string
	TriggerKind string
	WindowStart time.Time
	WindowEnd   time.Time
	Status      string
	Attempt     int
	LeaseUntil  time.Time
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// ErrOccurrenceNotFound marks a missing occurrence.
var ErrOccurrenceNotFound = errors.New("task: occurrence not found")

// ErrIterationNotFound marks a missing iteration.
var ErrIterationNotFound = errors.New("task: iteration not found")

const occurrenceColumns = "id, loop_id, trigger_kind, window_start, window_end, status, attempt, lease_until, created_at, updated_at"

// CreateOccurrence inserts a window idempotently. created reports whether
// this call inserted the row (the unique (loop, kind, window_start) wins).
func (s *Store) CreateOccurrence(ctx context.Context, loopID, kind string, windowStart, windowEnd time.Time, status string, now time.Time) (*Occurrence, bool, error) {
	if loopID == "" || kind == "" {
		return nil, false, invalidRequest("task: occurrence loop_id and kind are required")
	}
	if status == "" {
		status = "pending"
	}
	id := NewID()
	res, err := s.DB.ExecContext(ctx, `INSERT IGNORE INTO loop_occurrences (id, loop_id, trigger_kind, window_start, window_end, status, attempt, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, 0, ?, ?)`,
		id, loopID, kind, windowStart.UTC(), nullTime(windowEnd), status, now, now)
	if err != nil {
		return nil, false, fmt.Errorf("task: create occurrence: %w", err)
	}
	created := false
	if n, _ := res.RowsAffected(); n == 1 {
		created = true
	} else {
		// fetch the existing row
		var existingID string
		if err := s.DB.QueryRowContext(ctx, "SELECT id FROM loop_occurrences WHERE loop_id = ? AND trigger_kind = ? AND window_start = ?", loopID, kind, windowStart.UTC()).Scan(&existingID); err != nil {
			return nil, false, fmt.Errorf("task: find occurrence: %w", err)
		}
		id = existingID
	}
	o, err := s.GetOccurrence(ctx, id)
	if err != nil {
		return nil, false, err
	}
	return o, created, nil
}

// GetOccurrence reads one occurrence.
func (s *Store) GetOccurrence(ctx context.Context, id string) (*Occurrence, error) {
	row := s.DB.QueryRowContext(ctx, "SELECT "+occurrenceColumns+" FROM loop_occurrences WHERE id = ?", id)
	o, err := scanOccurrence(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrOccurrenceNotFound
	}
	return o, err
}

// ListOccurrences lists occurrences of a loop, newest window first.
func (s *Store) ListOccurrences(ctx context.Context, loopID, status string, limit int) ([]*Occurrence, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	q := "SELECT " + occurrenceColumns + " FROM loop_occurrences WHERE loop_id = ?"
	args := []any{loopID}
	if status != "" {
		q += " AND status = ?"
		args = append(args, status)
	}
	q += " ORDER BY window_start DESC LIMIT ?"
	args = append(args, limit)
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("task: list occurrences: %w", err)
	}
	defer rows.Close()
	var out []*Occurrence
	for rows.Next() {
		o, err := scanOccurrence(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// MaxOccurrenceWindow returns the newest window_start for a loop, if any.
func (s *Store) MaxOccurrenceWindow(ctx context.Context, loopID string) (time.Time, bool, error) {
	var t sql.NullTime
	err := s.DB.QueryRowContext(ctx, "SELECT MAX(window_start) FROM loop_occurrences WHERE loop_id = ?", loopID).Scan(&t)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("task: max occurrence window: %w", err)
	}
	if !t.Valid || t.Time.IsZero() {
		return time.Time{}, false, nil
	}
	return t.Time.UTC(), true, nil
}

// ClaimOccurrence moves a pending occurrence to dispatching with a lease.
func (s *Store) ClaimOccurrence(ctx context.Context, id, holderType, holderID string, ttl time.Duration, now time.Time) (bool, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE loop_occurrences SET status = 'dispatching', claimed_by_type = ?, claimed_by_id = ?, claimed_at = ?, lease_until = ?, attempt = attempt + 1, updated_at = ? WHERE id = ? AND status = 'pending'`,
		holderType, holderID, now, now.Add(ttl), now, id)
	if err != nil {
		return false, fmt.Errorf("task: claim occurrence: %w", err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// SetOccurrenceStatus updates an occurrence status.
func (s *Store) SetOccurrenceStatus(ctx context.Context, id, status string, now time.Time) error {
	if _, err := s.DB.ExecContext(ctx, "UPDATE loop_occurrences SET status = ?, updated_at = ? WHERE id = ?", status, now, id); err != nil {
		return fmt.Errorf("task: set occurrence status: %w", err)
	}
	return nil
}

// Iteration is one execution attempt of an occurrence (work.loop_iterations).
type Iteration struct {
	ID           string
	LoopID       string
	OccurrenceID string
	N            int64
	Status       string
	DispatchRef  string
	NextAction   string
	KickState    string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

const iterationColumns = "id, loop_id, COALESCE(occurrence_id,''), n, status, COALESCE(dispatch_ref,''), COALESCE(next_action,''), COALESCE(kick_state,''), created_at, updated_at"

// NextIteration increments loops.current_iteration and inserts the iteration
// for occurrenceID. maxIterations <= 0 means unlimited.
func (s *Store) NextIteration(ctx context.Context, loopID, occurrenceID string, dispatchRef string, maxIterations int, now time.Time) (*Iteration, error) {
	var out *Iteration
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		var cur int64
		if err := tx.QueryRowContext(ctx, "SELECT current_iteration FROM loops WHERE id = ? FOR UPDATE", loopID).Scan(&cur); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrLoopNotFound
			}
			return fmt.Errorf("task: next iteration read: %w", err)
		}
		if maxIterations > 0 && cur >= int64(maxIterations) {
			return ErrIterationLimit
		}
		n := cur + 1
		if _, err := tx.ExecContext(ctx, "UPDATE loops SET current_iteration = ?, version = version + 1, updated_at = ? WHERE id = ?", n, now, loopID); err != nil {
			return fmt.Errorf("task: next iteration update: %w", err)
		}
		id := NewID()
		if _, err := tx.ExecContext(ctx, `INSERT INTO loop_iterations (id, loop_id, occurrence_id, n, status, dispatch_ref, created_at, updated_at) VALUES (?, ?, ?, ?, 'pending', ?, ?, ?)`,
			id, loopID, nullStr(occurrenceID), n, nullStr(dispatchRef), now, now); err != nil {
			return fmt.Errorf("task: insert iteration: %w", err)
		}
		out = &Iteration{ID: id, LoopID: loopID, OccurrenceID: occurrenceID, N: n, Status: "pending", DispatchRef: dispatchRef, CreatedAt: now, UpdatedAt: now}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ErrIterationLimit marks a loop that reached max_iterations.
var ErrIterationLimit = errors.New("task: loop reached max_iterations")

// ListIterations lists iterations of a loop, newest first.
func (s *Store) ListIterations(ctx context.Context, loopID string, limit int) ([]*Iteration, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.DB.QueryContext(ctx, "SELECT "+iterationColumns+" FROM loop_iterations WHERE loop_id = ? ORDER BY n DESC LIMIT ?", loopID, limit)
	if err != nil {
		return nil, fmt.Errorf("task: list iterations: %w", err)
	}
	defer rows.Close()
	var out []*Iteration
	for rows.Next() {
		var it Iteration
		if err := rows.Scan(&it.ID, &it.LoopID, &it.OccurrenceID, &it.N, &it.Status, &it.DispatchRef, &it.NextAction, &it.KickState, &it.CreatedAt, &it.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, &it)
	}
	return out, rows.Err()
}

// CreateLoop inserts an active loop.
func (s *Store) CreateLoop(ctx context.Context, l *Loop, a Actor) (*Loop, error) {
	if l == nil || l.Name == "" || l.ProjectUID == "" || l.TeamUID == "" {
		return nil, invalidRequest("task: loop create: name, project_uid and team_uid are required")
	}
	if len(l.Trigger) == 0 {
		l.Trigger = json.RawMessage(`{"kind":"manual"}`)
	}
	if l.ID == "" {
		l.ID = NewID()
	}
	if l.Status == "" {
		l.Status = "active"
	}
	if l.MaxIterations == 0 {
		l.MaxIterations = 10
	}
	if l.MinIntervalSec <= 0 {
		l.MinIntervalSec = 60
	}
	if l.MaxIntervalSec <= 0 {
		l.MaxIntervalSec = 3600
	}
	now := s.now()
	l.Version, l.CreatedAt, l.UpdatedAt = 1, now, now
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO loops (id, team_uid, project_uid, name, goal, trigger_json, status, pause_sources_json, max_iterations, current_iteration, max_human_touch, human_touch_used, min_interval_seconds, max_interval_seconds, version, created_by_type, created_by_id, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, NULL, ?, 0, ?, 0, ?, ?, 1, ?, ?, ?, ?)`,
		l.ID, l.TeamUID, l.ProjectUID, l.Name, nullStr(l.Goal), string(l.Trigger), l.Status, l.MaxIterations, nullInt(l.MaxHumanTouch), l.MinIntervalSec, l.MaxIntervalSec, nullStr(a.Type), nullStr(a.ID), now, now); err != nil {
		return nil, fmt.Errorf("task: create loop: %w", err)
	}
	return l, nil
}

// LoopAction pauses/resumes a loop with pause-source accumulation.
func (s *Store) LoopAction(ctx context.Context, loopID, action, source string) (*Loop, error) {
	if source == "" {
		source = "user"
	}
	now := s.now()
	var out *Loop
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx, "SELECT "+loopColumns+" FROM loops WHERE id = ? FOR UPDATE", loopID)
		l, err := scanLoop(row)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrLoopNotFound
		}
		if err != nil {
			return err
		}
		sources := l.PauseSources
		status := l.Status
		switch action {
		case "pause":
			status = "paused"
			found := false
			for _, x := range sources {
				if x == source {
					found = true
				}
			}
			if !found {
				sources = append(sources, source)
			}
		case "resume":
			next := make([]string, 0, len(sources))
			for _, x := range sources {
				if x != source {
					next = append(next, x)
				}
			}
			sources = next
			if len(sources) > 0 {
				status = "paused"
			} else {
				status = "active"
			}
		default:
			return invalidRequest("task: loop action must be pause|resume")
		}
		var raw any
		if len(sources) > 0 {
			enc, _ := json.Marshal(sources)
			raw = string(enc)
		}
		if _, err := tx.ExecContext(ctx, "UPDATE loops SET status = ?, pause_sources_json = ?, version = version + 1, updated_at = ? WHERE id = ?", status, raw, now, loopID); err != nil {
			return fmt.Errorf("task: loop action: %w", err)
		}
		l.Status, l.PauseSources, l.Version, l.UpdatedAt = status, sources, l.Version+1, now
		out = l
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func scanOccurrence(r rowScanner) (*Occurrence, error) {
	var o Occurrence
	var we, lu sql.NullTime
	err := r.Scan(&o.ID, &o.LoopID, &o.TriggerKind, &o.WindowStart, &we, &o.Status, &o.Attempt, &lu, &o.CreatedAt, &o.UpdatedAt)
	if err != nil {
		return nil, err
	}
	if we.Valid {
		o.WindowEnd = we.Time
	}
	if lu.Valid {
		o.LeaseUntil = lu.Time
	}
	return &o, nil
}

func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}

func nullInt(n int) any {
	if n == 0 {
		return nil
	}
	return n
}
