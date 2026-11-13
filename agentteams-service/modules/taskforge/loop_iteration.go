package taskforge

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// LoopIteration is one EXECUTE/VERIFY/JUDGE cycle of a loop.
type LoopIteration struct {
	ID            string     `json:"id"`
	LoopID        string     `json:"loop_id"`
	OccurrenceID  string     `json:"occurrence_id"`
	N             int        `json:"n"`
	Status        string     `json:"status"`
	ExecutorType  string     `json:"executor_type,omitempty"`
	ExecutorID    string     `json:"executor_id,omitempty"`
	CriticType    string     `json:"critic_type,omitempty"`
	CriticID      string     `json:"critic_id,omitempty"`
	ReviewVerdict string     `json:"review_verdict,omitempty"`
	NextAction    string     `json:"next_action,omitempty"`
	Summary       string     `json:"summary,omitempty"`
	StartedAt     *time.Time `json:"started_at,omitempty"`
	FinishedAt    *time.Time `json:"finished_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

// ClaimLoopOccurrence leases one pending occurrence. A second claim while the
// lease is live is a conflict; an expired lease can be re-claimed.
func (s *Store) ClaimLoopOccurrence(ctx context.Context, loopID, occurrenceID, holderType, holderID string, ttl time.Duration) (*LoopOccurrence, error) {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	now := s.now()
	res, err := s.DB.ExecContext(ctx, `
UPDATE loop_occurrences
SET status = 'claimed', claimed_by_type = NULLIF(?, ''), claimed_by_id = NULLIF(?, ''),
    claimed_at = ?, lease_until = ?, attempt = attempt + 1, updated_at = ?
WHERE id = ? AND loop_id = ? AND status IN ('pending','claimed') AND (lease_until IS NULL OR lease_until < ?)`,
		holderType, holderID, now, now.Add(ttl), now, occurrenceID, loopID, now)
	if err != nil {
		return nil, fmt.Errorf("taskforge: claim occurrence: %w", err)
	}
	if affected, _ := res.RowsAffected(); affected != 1 {
		return nil, ErrConflict
	}
	return s.GetLoopOccurrence(ctx, occurrenceID)
}

func (s *Store) GetLoopOccurrence(ctx context.Context, id string) (*LoopOccurrence, error) {
	occurrence := &LoopOccurrence{}
	err := s.DB.QueryRowContext(ctx, `
SELECT id, loop_id, trigger_kind, window_start, status, attempt, created_at
FROM loop_occurrences WHERE id = ?`, id).
		Scan(&occurrence.ID, &occurrence.LoopID, &occurrence.TriggerKind, &occurrence.WindowStart,
			&occurrence.Status, &occurrence.Attempt, &occurrence.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("taskforge: get occurrence: %w", err)
	}
	return occurrence, nil
}

type CreateIterationInput struct {
	LoopID       string
	OccurrenceID string
	ExecutorType string
	ExecutorID   string
	CriticType   string
	CriticID     string
	ActorType    string
	ActorID      string
	RequestID    string
}

// CreateLoopIteration enforces the iteration cap and the critic != executor
// separation.
func (s *Store) CreateLoopIteration(ctx context.Context, in CreateIterationInput) (*LoopIteration, error) {
	if in.ExecutorID != "" && in.CriticID != "" && in.ExecutorID == in.CriticID {
		return nil, fmt.Errorf("%w: critic must differ from executor", ErrInvalidRequest)
	}
	now := s.now()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("taskforge: begin: %w", err)
	}
	defer tx.Rollback()
	var (
		status        string
		current       int
		maxIterations sql.NullInt64
	)
	err = tx.QueryRowContext(ctx, "SELECT status, current_iteration, max_iterations FROM loops WHERE id = ? FOR UPDATE", in.LoopID).
		Scan(&status, &current, &maxIterations)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("taskforge: lock loop: %w", err)
	}
	if status != "active" {
		return nil, fmt.Errorf("%w: loop is %s", ErrInvalidTransition, status)
	}
	if maxIterations.Valid && int64(current) >= maxIterations.Int64 {
		return nil, fmt.Errorf("%w: max_iterations reached", ErrConflict)
	}
	if in.OccurrenceID != "" {
		var occurrenceLoop string
		if err := tx.QueryRowContext(ctx,
			"SELECT loop_id FROM loop_occurrences WHERE id = ?", in.OccurrenceID).Scan(&occurrenceLoop); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, ErrNotFound
			}
			return nil, fmt.Errorf("taskforge: iteration occurrence: %w", err)
		}
		if occurrenceLoop != in.LoopID {
			return nil, fmt.Errorf("%w: occurrence belongs to another loop", ErrInvalidRequest)
		}
	}
	n := current + 1
	id, err := newID("iter-")
	if err != nil {
		return nil, err
	}
	iteration := &LoopIteration{
		ID: id, LoopID: in.LoopID, OccurrenceID: in.OccurrenceID, N: n, Status: "pending",
		ExecutorType: in.ExecutorType, ExecutorID: in.ExecutorID,
		CriticType: in.CriticType, CriticID: in.CriticID, CreatedAt: now,
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO loop_iterations (id, loop_id, occurrence_id, n, status, executor_type, executor_id,
                             critic_type, critic_id, created_at, updated_at)
VALUES (?, ?, ?, ?, 'pending', NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), ?, ?)`,
		iteration.ID, iteration.LoopID, iteration.OccurrenceID, iteration.N,
		iteration.ExecutorType, iteration.ExecutorID, iteration.CriticType, iteration.CriticID, now, now); err != nil {
		return nil, fmt.Errorf("taskforge: insert iteration: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		"UPDATE loops SET current_iteration = ?, version = version + 1, updated_at = ? WHERE id = ?", n, now, in.LoopID); err != nil {
		return nil, fmt.Errorf("taskforge: advance loop: %w", err)
	}
	if err := appendAudit(ctx, tx, in.RequestID, "loop.iteration.create", "", "", "", in.ActorType, in.ActorID, int64(n), now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("taskforge: commit: %w", err)
	}
	return iteration, nil
}

// FinishLoopIteration records the VERIFY verdict and the JUDGE next_action as
// separate fields. wait_human/max iteration handling stays in the scheduler.
func (s *Store) FinishLoopIteration(ctx context.Context, loopID, iterationID, verdict, nextAction, summary string) (*LoopIteration, error) {
	switch verdict {
	case "achieved", "not_achieved", "undecidable":
	default:
		return nil, fmt.Errorf("%w: invalid review_verdict %q", ErrInvalidRequest, verdict)
	}
	switch nextAction {
	case "continue", "adjust", "wait", "end":
	default:
		return nil, fmt.Errorf("%w: invalid next_action %q", ErrInvalidRequest, nextAction)
	}
	now := s.now()
	res, err := s.DB.ExecContext(ctx, `
UPDATE loop_iterations SET status = 'completed', review_verdict = ?, next_action = ?, summary = ?,
                           finished_at = ?, updated_at = ?
WHERE id = ? AND loop_id = ? AND status = 'pending'`, verdict, nextAction, summary, now, now, iterationID, loopID)
	if err != nil {
		return nil, fmt.Errorf("taskforge: finish iteration: %w", err)
	}
	if affected, _ := res.RowsAffected(); affected != 1 {
		return nil, ErrConflict
	}
	return s.GetLoopIteration(ctx, iterationID)
}

func (s *Store) GetLoopIteration(ctx context.Context, id string) (*LoopIteration, error) {
	iteration := &LoopIteration{}
	var started, finished sql.NullTime
	err := s.DB.QueryRowContext(ctx, `
SELECT id, loop_id, occurrence_id, n, status, COALESCE(executor_type,''), COALESCE(executor_id,''),
       COALESCE(critic_type,''), COALESCE(critic_id,''), COALESCE(review_verdict,''), COALESCE(next_action,''),
       COALESCE(summary,''), started_at, finished_at, created_at
FROM loop_iterations WHERE id = ?`, id).
		Scan(&iteration.ID, &iteration.LoopID, &iteration.OccurrenceID, &iteration.N, &iteration.Status,
			&iteration.ExecutorType, &iteration.ExecutorID, &iteration.CriticType, &iteration.CriticID,
			&iteration.ReviewVerdict, &iteration.NextAction, &iteration.Summary,
			&started, &finished, &iteration.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("taskforge: get iteration: %w", err)
	}
	if started.Valid {
		value := started.Time
		iteration.StartedAt = &value
	}
	if finished.Valid {
		value := finished.Time
		iteration.FinishedAt = &value
	}
	return iteration, nil
}

func (s *Store) ListLoopIterations(ctx context.Context, loopID string, limit int) ([]*LoopIteration, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	rows, err := s.DB.QueryContext(ctx, `
SELECT id, loop_id, occurrence_id, n, status, COALESCE(executor_type,''), COALESCE(executor_id,''),
       COALESCE(critic_type,''), COALESCE(critic_id,''), COALESCE(review_verdict,''), COALESCE(next_action,''),
       COALESCE(summary,''), started_at, finished_at, created_at
FROM loop_iterations WHERE loop_id = ? ORDER BY n ASC LIMIT ?`, loopID, limit)
	if err != nil {
		return nil, fmt.Errorf("taskforge: list iterations: %w", err)
	}
	defer rows.Close()
	var out []*LoopIteration
	for rows.Next() {
		iteration := &LoopIteration{}
		var started, finished sql.NullTime
		if err := rows.Scan(&iteration.ID, &iteration.LoopID, &iteration.OccurrenceID, &iteration.N,
			&iteration.Status, &iteration.ExecutorType, &iteration.ExecutorID, &iteration.CriticType,
			&iteration.CriticID, &iteration.ReviewVerdict, &iteration.NextAction, &iteration.Summary,
			&started, &finished, &iteration.CreatedAt); err != nil {
			return nil, fmt.Errorf("taskforge: scan iteration: %w", err)
		}
		if started.Valid {
			value := started.Time
			iteration.StartedAt = &value
		}
		if finished.Valid {
			value := finished.Time
			iteration.FinishedAt = &value
		}
		out = append(out, iteration)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("taskforge: list iterations: %w", err)
	}
	return out, nil
}
